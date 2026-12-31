package device

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/desktopdevice"
	"clara/ent/cloud/device"
	"clara/ent/cloud/session"
	"clara/pkg/tool/shell"
	"clara/pkg/util/errs"
)

const (
	statusUnsupported = "device_status_unsupported"
	statusRestricted  = "device_status_restricted"
	statusTimeout     = "device_status_timeout"
	statusFailed      = "device_status_failed"
)

type Status struct {
	Name, State, Reason                             string
	Enabled                                         bool
	LastSeenAt, SpecSampledAt, SampledAt, CheckedAt int64
	Spec                                            *StatusSpec
	Usage                                           *StatusUsage
	Missing                                         map[string]string
}

// Status reads the latest check without dispatching commands or opening SSH.
func (s *Service) Status(ctx context.Context, owner, kind, id string) (Status, error) {
	if id == "" {
		return Status{}, ErrInvalid
	}
	switch kind {
	case "desktop":
		return s.desktopStatus(ctx, owner, id, false)
	case "ssh":
		row, err := s.DB.Device.Query().Where(device.AccountIDEQ(owner), device.AliasEQ(id),
			device.HasAccountWith(account.DisabledEQ(false))).Only(ctx)
		if err != nil {
			return Status{}, err
		}
		return s.SSHStatus(row, true), nil
	default:
		return Status{}, ErrInvalid
	}
}

// CollectStatus runs one background check. It never counts as conversation activity.
func (s *Service) CollectStatus(ctx context.Context, owner, kind, id string) (Status, error) {
	ctx = withoutToolWorkspace(ctx)
	switch kind {
	case "desktop":
		return s.desktopStatus(ctx, owner, id, true)
	case "ssh":
		return s.collectSSH(ctx, owner, id)
	default:
		return Status{}, ErrInvalid
	}
}

// A failed check replaces the previous readings, but not the complete specification.
type statusSnapshot struct {
	State, Reason string
	SampledAt     int64
	Usage         *StatusUsage
	Missing       map[string]string
	PartialSpec   *StatusSpec
}

func (d Status) snapshot() ([]byte, error) {
	sample := statusSnapshot{State: d.State, Reason: d.Reason, SampledAt: d.SampledAt, Usage: d.Usage, Missing: d.Missing}
	if d.SpecSampledAt != d.CheckedAt && (d.SampledAt != 0 || d.Reason == statusUnsupported) {
		sample.PartialSpec = d.Spec
	}
	return json.Marshal(sample)
}

func (d *Status) applySnapshot(data []byte, at int64) {
	d.CheckedAt = at
	if at == 0 {
		d.Reason = "device_status_pending"
		return
	}
	// Allow for the next check to complete, but hide readings after two missed cycles.
	if time.Since(time.UnixMilli(at)) >= 2*statusInterval {
		d.Reason = "device_status_stale"
		return
	}
	var sample statusSnapshot
	if json.Unmarshal(data, &sample) != nil {
		d.Reason = statusFailed
		return
	}
	if d.State == "unknown" {
		d.State = sample.State
	}
	d.Reason, d.SampledAt, d.Usage, d.Missing = sample.Reason, sample.SampledAt, sample.Usage, sample.Missing
	if sample.PartialSpec != nil {
		d.Spec = sample.PartialSpec
	}
}

// The same installation ID can be registered again with a new login.
type cachedSpec struct {
	StatusSpec
	Session string `json:"session,omitempty"`
}

func (d *Status) restore(data []byte, at int64, login string) {
	var spec cachedSpec
	if at > 0 && json.Unmarshal(data, &spec) == nil && spec.Session == login {
		d.Spec, d.SpecSampledAt = &spec.StatusSpec, at
	}
}

// Only replace a saved specification when every field was sampled. A partial
// reading can still supply live values and supplement the last good snapshot.
func (d *Status) sample(output string, at int64, login string) []byte {
	spec, usage := parseStatus(output)
	switch spec.OS {
	case "":
		d.Reason = statusRestricted
		return nil
	case "linux", "macos", "windows":
	default:
		d.Spec, d.SpecSampledAt, d.Reason = &spec, 0, statusUnsupported
		return nil
	}
	d.SampledAt = at
	if spec.OS == "windows" {
		usage.Load1 = nil
	}
	if usage != (StatusUsage{}) {
		d.Usage = &usage
	}
	d.Missing = make(map[string]string)
	missing := func(name string, absent bool) {
		if absent {
			d.Missing[name] = statusFailed
			d.Reason = "device_status_partial"
		}
	}
	missing("arch", spec.Arch == "")
	missing("hostname", spec.Hostname == "")
	missing("volume", spec.Volume == "")
	missing("cpus", spec.CPUs == 0)
	missing("memory_bytes", spec.MemoryBytes == 0)
	missing("disk_bytes", spec.DiskBytes == 0)
	var data []byte
	if len(d.Missing) == 0 {
		d.SpecSampledAt = at
		data, _ = json.Marshal(cachedSpec{StatusSpec: spec, Session: login})
	} else if old := d.Spec; old != nil && old.OS == spec.OS {
		spec.Arch = cmp.Or(spec.Arch, old.Arch)
		spec.Hostname = cmp.Or(spec.Hostname, old.Hostname)
		spec.Volume = cmp.Or(spec.Volume, old.Volume)
		spec.CPUs = cmp.Or(spec.CPUs, old.CPUs)
		spec.MemoryBytes = cmp.Or(spec.MemoryBytes, old.MemoryBytes)
		spec.DiskBytes = cmp.Or(spec.DiskBytes, old.DiskBytes)
	} else {
		d.SpecSampledAt = 0
	}
	d.Spec = &spec
	missing("cpu_percent", usage.CPUPercent == nil)
	missing("memory_percent", usage.MemoryPercent == nil)
	missing("disk_percent", usage.DiskPercent == nil)
	if spec.OS == "windows" {
		d.Missing["load_1"] = statusUnsupported
	} else {
		missing("load_1", usage.Load1 == nil)
	}
	return data
}

func (s *Service) desktopStatus(ctx context.Context, owner, id string, collect bool) (Status, error) {
	row, err := s.DB.DesktopDevice.Query().Where(desktopdevice.AccountIDEQ(owner), desktopdevice.DeviceIDEQ(id),
		desktopdevice.HasAccountWith(account.DisabledEQ(false))).Only(ctx)
	if err != nil {
		return Status{}, err
	}
	login, err := s.DB.Session.Query().Where(session.AccountIDEQ(owner), session.DesktopEQ(true), session.ClientIDEQ(id)).
		Select(session.FieldID, session.FieldPlatform).Only(ctx)
	if err != nil {
		return Status{}, err
	}
	d := Status{Name: cmp.Or(row.CustomName, row.Name), Enabled: row.Enabled, LastSeenAt: row.LastSeenAt, CheckedAt: row.StatusCheckedAt, State: "offline"}
	d.restore(row.StatusSpec, row.SpecSampledAt, login.ID)
	if d.Spec == nil && login.Platform != "" {
		d.Spec = &StatusSpec{OS: login.Platform}
	}
	key := desktopKey{owner, id}
	link := s.desktops.lookup(key)
	if link != nil && link.session == login.ID {
		d.State = "online"
	}
	if !d.Enabled {
		d.Reason = DesktopPaused
		return d, nil
	}
	if d.State != "online" {
		d.Reason = "device_offline"
		return d, nil
	}

	if !collect {
		d.applySnapshot(row.StatusSnapshot, row.StatusCheckedAt)
		return d, nil
	}
	link.mu.Lock()
	generation := link.generation
	link.mu.Unlock()

	limits := s.Settings.Limits()
	query, cancel := context.WithTimeout(ctx, limits.HTTPTimeout)
	defer cancel()
	query, _ = MonitorDesktops(query, &DesktopIdentity{ID: id, Session: login.ID})
	query = context.WithValue(query, finishFrameKey{}, true)
	var command string
	switch strings.ToLower(link.hello.Shell) {
	case "pwsh.exe", "powershell.exe":
		command = windowsStatus
	case "cmd.exe":
		command = statusCommand("windows")
	default:
		command = statusCommand(login.Platform)
	}
	result, err := s.DesktopCommand(query, owner, id, shell.Spec{Command: command,
		Workdir: link.hello.Home, OneShot: true, Timeout: limits.HTTPTimeout, MaxOutput: limits.OutputBytes})
	d.CheckedAt = time.Now().UnixMilli()
	var spec []byte
	switch {
	case ctx.Err() != nil:
		return Status{}, ctx.Err()
	case s.desktops.lookup(key) != link || errors.Is(err, errOffline):
		d.State, d.Reason = "offline", "device_offline"
		return d, nil
	case errors.Is(err, errPaused):
		d.Enabled, d.Reason = false, DesktopPaused
		return d, nil
	case query.Err() != nil || result.TimedOut:
		d.Reason = statusTimeout
	case errs.IsCode(err, errs.CodeUnsupported):
		d.Reason = statusUnsupported
	case errs.IsCode(err, errs.CodeForbidden):
		d.Reason = statusRestricted
	case err != nil:
		d.Reason = statusFailed
	default:
		spec = d.sample(result.Output, d.CheckedAt, login.ID)
	}
	snapshot, err := d.snapshot()
	if err != nil {
		return Status{}, err
	}
	// A reconnect or pause can invalidate a response even for the same login.
	s.desktops.changes.Lock()
	defer s.desktops.changes.Unlock()
	link.mu.Lock()
	current := link.enabled && link.generation == generation
	link.mu.Unlock()
	if !current || s.desktops.lookup(key) != link {
		return Status{}, ErrDeviceChanged
	}
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		update := tx.DesktopDevice.Update().Where(desktopdevice.IDEQ(row.ID), desktopdevice.AccountIDEQ(owner),
			desktopdevice.EnabledEQ(true), desktopdevice.StatusCheckedAtEQ(row.StatusCheckedAt),
			desktopdevice.HasAccountWith(account.DisabledEQ(false), account.HasSessionsWith(session.IDEQ(login.ID), session.ClientIDEQ(id)))).
			SetStatusSnapshot(snapshot).SetStatusCheckedAt(d.CheckedAt)
		if spec != nil {
			update.SetStatusSpec(spec).SetSpecSampledAt(d.SpecSampledAt)
		}
		n, err := update.Save(ctx)
		if err == nil && n == 0 {
			return ErrDeviceChanged
		}
		return err
	})
	return d, err
}
