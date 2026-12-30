package device

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/device"
	"clara/pkg/tool/shell"
	"clara/pkg/util/sshclient"
)

func sshStatusBase(row *ent.Device) Status {
	d := Status{Name: row.Alias, State: "unknown", Enabled: row.Enabled, LastSeenAt: row.LastSeenAt}
	if row.Connected {
		d.LastSeenAt = max(d.LastSeenAt, row.CheckedAt)
	}
	d.restore(row.StatusSpec, row.SpecSampledAt, "")
	return d
}

// SSHStatus uses the same saved check for the list and detail views.
// Manual SFTP tests remain independent of shell access and resource sampling.
func (s *Service) SSHStatus(row *ent.Device, accountEnabled bool) Status {
	d := sshStatusBase(row)
	s.ssh.mu.Lock()
	enabled, disabledAt := s.ssh.ctx != nil, s.ssh.disabledAt
	s.ssh.mu.Unlock()
	switch {
	case !enabled:
		d.Enabled, d.Reason = false, "ssh_disabled"
	case !accountEnabled || !row.Enabled || row.KeyID == "":
		d.Enabled, d.Reason = false, DesktopPaused
	case row.StatusCheckedAt <= disabledAt:
		d.Reason = "device_status_pending"
	default:
		d.applySnapshot(row.StatusSnapshot, row.StatusCheckedAt)
	}
	return d
}

func (s *Service) collectSSH(ctx context.Context, owner, alias string) (Status, error) {
	limits := s.Settings.Limits()
	query, cancel := context.WithTimeout(ctx, limits.HTTPTimeout)
	defer cancel()
	row, runner, err := s.runner(query, owner, alias)
	if errors.Is(err, ErrSSHDisabled) {
		return s.Status(ctx, owner, "ssh", alias)
	}
	if row == nil {
		return Status{}, err
	}
	if !row.Enabled || row.KeyID == "" {
		return s.SSHStatus(row, true), nil
	}
	d := sshStatusBase(row)
	var output string
	if err == nil {
		spec := shell.Spec{Timeout: limits.HTTPTimeout, MaxOutput: limits.OutputBytes, OneShot: true}
		output, err = d.querySSH(query, runner, spec)
	} else if !isSSHConnectionError(err) && !errors.Is(err, context.DeadlineExceeded) {
		return Status{}, err
	}
	d.CheckedAt = time.Now().UnixMilli()
	var spec []byte
	var network *net.OpError
	switch {
	case ctx.Err() != nil:
		return Status{}, ctx.Err()
	case errors.Is(err, ErrDeviceChanged):
		return Status{}, err
	case errors.Is(err, ErrSSHDisabled) || runner.access == nil || runner.access.Err() != nil:
		d.Enabled, d.Reason = false, "ssh_disabled"
		return d, nil
	case query.Err() != nil || errors.Is(err, context.DeadlineExceeded):
		d.Reason = statusTimeout
	case isSSHConnectionError(err) || errors.As(err, &network):
		d.Reason = "device_status_unreachable"
		if errors.As(err, &network) && network.Op == "dial" {
			d.State = "offline"
		}
	case err != nil:
		// An authenticated host may allow SFTP but reject exec channels.
		d.State, d.Reason = "online", statusRestricted
	default:
		d.State = "online"
		spec = d.sample(output, d.CheckedAt, "")
	}
	snapshot, err := d.snapshot()
	if err != nil {
		return Status{}, err
	}
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		if runner.access.Err() != nil {
			return ErrSSHDisabled
		}
		update := tx.Device.Update().Where(device.IDEQ(row.ID), device.AccountIDEQ(owner), device.RevisionEQ(row.Revision),
			device.EnabledEQ(true), device.StatusCheckedAtEQ(row.StatusCheckedAt), device.HasAccountWith(account.DisabledEQ(false))).
			SetStatusSnapshot(snapshot).SetStatusCheckedAt(d.CheckedAt)
		if spec != nil {
			update.SetStatusSpec(spec).SetSpecSampledAt(d.SpecSampledAt)
		}
		count, err := update.Save(ctx)
		if err != nil {
			return err
		}
		if count == 0 {
			return ErrDeviceChanged
		}
		if d.State == "online" {
			d.LastSeenAt = max(d.LastSeenAt, d.CheckedAt)
			return tx.Device.Update().Where(device.IDEQ(row.ID), device.LastSeenAtLT(d.CheckedAt)).SetLastSeenAt(d.CheckedAt).Exec(ctx)
		}
		return nil
	})
	return d, err
}

func isSSHConnectionError(err error) bool {
	var stage *sshclient.Error
	return errors.As(err, &stage) || errors.Is(err, sshclient.ErrHandshake)
}

func (d *Status) querySSH(ctx context.Context, runner shell.Runner, spec shell.Spec) (string, error) {
	run := func(command string) (string, int, error) {
		spec.Command = command
		process, err := runner.Start(ctx, spec)
		if err != nil {
			return "", 0, err
		}
		defer process.Close()
		var output strings.Builder
		for {
			poll, err := process.Poll(ctx, spec.Timeout)
			if err != nil {
				return "", 0, err
			}
			if poll.TimedOut {
				return "", 0, context.DeadlineExceeded
			}
			output.WriteString(poll.Output)
			if !poll.Running {
				return output.String(), poll.ExitCode, nil
			}
		}
	}
	var platform string
	if d.Spec != nil {
		platform = d.Spec.OS
	}
	if platform == "" {
		// Avoid sending a multiline POSIX script to cmd.exe. After a complete
		// sample the saved platform makes each refresh a single SSH exec.
		output, code, err := run("uname -s")
		if err != nil || strings.Contains(strings.ToLower(output), "sftp connections only") {
			return "", err
		}
		if code != 0 || strings.Contains(output, "MINGW") || strings.Contains(output, "Windows_NT") {
			platform = "windows"
		}
	}
	output, _, err := run(statusCommand(platform))
	return output, err
}
