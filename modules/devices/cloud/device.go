package device

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/device"
	"clara/ent/cloud/sshkey"
	"clara/internal/apperror"
	"clara/internal/secret"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/settings/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/util/sshclient"
	"clara/pkg/util/transferidle"
)

var (
	ErrInvalid         = errors.New("invalid device configuration")
	ErrAliasExists     = apperror.New("device_alias_exists", "Connection alias already exists")
	ErrKeyInUse        = apperror.New("device_key_in_use", "An SSH connection still uses this key")
	ErrKeyRequired     = apperror.New("device_key_required", "Select an available account SSH key")
	ErrDeviceInUse     = apperror.New("device_jump_in_use", "Another SSH connection still uses this jump host")
	ErrDeviceChanged   = errors.New("device configuration changed during probe")
	ErrJumpUnavailable = apperror.New("device_jump_unavailable", "The SSH jump host is unavailable")
)

var aliasPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

type Service struct {
	Settings   *runtimesettings.Store
	Containers Containers
	DB         *store.Store
	key        *secret.Box
	ssh        sshAccess
	desktops   desktopHub
	activity   activityRegistry
	monitor    statusMonitor
}

type Config struct {
	AccountID, Alias, Address, Username, Fingerprint string
	KeyID, JumpAlias                                 string
	Enabled, PreserveJump, CreateOnly                bool
}

func New(database *store.Store, key *secret.Box) (*Service, error) {
	if key == nil {
		return nil, secret.ErrUnavailable
	}
	return &Service{DB: database, key: key}, nil
}

type adminActorKey struct{}

// WithAdminActor identifies the administrator making a configuration change.
func WithAdminActor(ctx context.Context, actor audit.Actor) context.Context {
	return context.WithValue(ctx, adminActorKey{}, actor)
}

func recordAdminChange(ctx context.Context, tx *ent.Tx, accountID, action string, details map[string]any) error {
	actor, ok := ctx.Value(adminActorKey{}).(audit.Actor)
	if !ok || action == "" {
		return nil
	}
	return audit.Record(ctx, tx, actor, action, accountID, nil, nil, details)
}

func (s *Service) write(ctx context.Context, accountID string, run func(*ent.Tx) error) error {
	return s.change(ctx, accountID, "", nil, run)
}

func (s *Service) change(ctx context.Context, accountID, action string, details map[string]any, run func(*ent.Tx) error) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		owner, err := s.DB.LockAccount(ctx, tx, accountID)
		if err != nil {
			return err
		}
		_, admin := ctx.Value(adminActorKey{}).(audit.Actor)
		if owner.Disabled && (!admin || action == "") {
			return &ent.NotFoundError{}
		}
		if err := run(tx); err != nil {
			return err
		}
		return recordAdminChange(ctx, tx, accountID, action, details)
	})
}

func validateAddress(value Config) error {
	host, portText, err := net.SplitHostPort(value.Address)
	port, portErr := strconv.Atoi(portText)
	if err != nil || host == "" || strings.ContainsFunc(host, unicode.IsSpace) || strings.ContainsFunc(host, unicode.IsControl) ||
		portErr != nil || port < 1 || port > 65535 || value.Username == "" || len(value.Username) > 128 ||
		strings.ContainsFunc(value.Username, unicode.IsControl) {
		return apperror.Wrap(ErrInvalid, "device_address_invalid", "Enter a valid host, port, and SSH user", nil)
	}
	if value.Fingerprint != "" {
		encoded, hasPrefix := strings.CutPrefix(value.Fingerprint, "SHA256:")
		key, err := base64.RawStdEncoding.DecodeString(encoded)
		if !hasPrefix || err != nil || len(key) != 32 {
			return apperror.Wrap(ErrInvalid, "device_fingerprint_invalid", "Server host fingerprint must use SHA256 format", nil)
		}
	}
	return nil
}

func sameHostAddress(left, right string) bool {
	leftHost, leftPort, leftErr := net.SplitHostPort(left)
	rightHost, rightPort, rightErr := net.SplitHostPort(right)
	leftNumber, leftPortErr := strconv.Atoi(leftPort)
	rightNumber, rightPortErr := strconv.Atoi(rightPort)
	return leftErr == nil && rightErr == nil && leftPortErr == nil && rightPortErr == nil &&
		leftHost == rightHost && leftNumber == rightNumber
}

func (s *Service) Put(ctx context.Context, value Config) error {
	if !aliasPattern.MatchString(value.Alias) {
		return fmt.Errorf("%w: invalid device alias", ErrInvalid)
	}
	if !value.CreateOnly && !value.Enabled && value.Address == "" {
		return s.SetEnabled(ctx, value.AccountID, value.Alias, false)
	}
	if err := validateAddress(value); err != nil {
		return err
	}
	details := map[string]any{"alias": value.Alias, "enabled": value.Enabled}
	err := s.change(ctx, value.AccountID, "account.ssh.put", details, func(tx *ent.Tx) error {
		current, err := tx.Device.Query().Where(device.AccountIDEQ(value.AccountID), device.AliasEQ(value.Alias)).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if current != nil {
			if value.CreateOnly {
				return ErrAliasExists
			}
			if value.PreserveJump {
				value.JumpAlias = current.JumpAlias
			}
			if value.KeyID == "" {
				value.KeyID = current.KeyID
			}
			if value.Fingerprint == "" && sameHostAddress(value.Address, current.Address) {
				value.Fingerprint = current.Fingerprint
			}
		} else if value.KeyID == "" {
			key, err := publicKeys(tx.SSHKey.Query(), value.AccountID).First(ctx)
			if ent.IsNotFound(err) {
				key, err = s.createKey(ctx, tx, value.AccountID, defaultKeyName)
			}
			if err != nil {
				return err
			}
			value.KeyID = key.ID
		}
		if err := validateLinks(ctx, tx, value); err != nil {
			return err
		}
		details["key_id"], details["jump_alias"] = value.KeyID, value.JumpAlias
		if current == nil {
			return tx.Device.Create().SetAccountID(value.AccountID).SetAlias(value.Alias).
				SetAddress(value.Address).SetUsername(value.Username).SetFingerprint(value.Fingerprint).
				SetKeyID(value.KeyID).SetJumpAlias(value.JumpAlias).
				SetEnabled(value.Enabled).Exec(ctx)
		}
		if current.Address == value.Address && current.Username == value.Username && current.Fingerprint == value.Fingerprint &&
			current.KeyID == value.KeyID && current.JumpAlias == value.JumpAlias {
			return setEnabled(ctx, tx, current, value.Enabled)
		}
		if err := tx.Device.UpdateOneID(current.ID).SetAddress(value.Address).SetUsername(value.Username).SetFingerprint(value.Fingerprint).
			SetKeyID(value.KeyID).SetJumpAlias(value.JumpAlias).SetEnabled(value.Enabled).
			ClearStatusSpec().SetSpecSampledAt(0).SetLastSeenAt(0).
			ClearStatusSnapshot().SetStatusCheckedAt(0).
			SetCheckedAt(0).SetConnected(false).SetProbeFailure("").SetProbeFailureAlias("").AddRevision(1).Exec(ctx); err != nil {
			return err
		}
		return invalidateDependents(ctx, tx, current, true)
	})
	if err == nil {
		s.monitor.wake()
	}
	return err
}

func validateLinks(ctx context.Context, tx *ent.Tx, value Config) error {
	if value.KeyID == "" {
		if value.Enabled {
			return ErrKeyRequired
		}
	} else {
		keyExists, err := tx.SSHKey.Query().Where(sshkey.AccountIDEQ(value.AccountID), sshkey.IDEQ(value.KeyID)).Exist(ctx)
		if err != nil {
			return err
		}
		if !keyExists {
			return ErrKeyRequired
		}
	}
	if value.JumpAlias == "" {
		return nil
	}
	devices, err := tx.Device.Query().Where(device.AccountIDEQ(value.AccountID)).
		Select(device.FieldAlias, device.FieldJumpAlias).All(ctx)
	if err != nil {
		return err
	}
	graph := devicesByAlias(devices)
	graph[value.Alias] = &ent.Device{Alias: value.Alias, JumpAlias: value.JumpAlias}
	_, err = connectionPath(graph, value.Alias)
	return err
}

func devicesByAlias(devices []*ent.Device) map[string]*ent.Device {
	graph := make(map[string]*ent.Device, len(devices))
	for _, item := range devices {
		graph[item.Alias] = item
	}
	return graph
}

func connectionPath(graph map[string]*ent.Device, alias string) ([]*ent.Device, error) {
	var path []*ent.Device
	seen := make(map[string]bool)
	for alias != "" {
		if seen[alias] {
			return nil, &sshclient.Error{Stage: "configuration", Alias: alias,
				Err: apperror.Wrap(ErrInvalid, "device_jump_cycle", "SSH connections form a jump cycle", nil)}
		}
		seen[alias] = true
		item := graph[alias]
		if item == nil {
			return nil, &sshclient.Error{Stage: "configuration", Alias: alias, Err: ErrJumpUnavailable}
		}
		path = append(path, item)
		alias = item.JumpAlias
	}
	slices.Reverse(path)
	return path, nil
}

func downstreamDevices(devices []*ent.Device, alias string) []*ent.Device {
	children := make(map[string][]*ent.Device)
	for _, item := range devices {
		children[item.JumpAlias] = append(children[item.JumpAlias], item)
	}
	seen := map[string]bool{alias: true}
	queue := []string{alias}
	var downstream []*ent.Device
	for index := 0; index < len(queue); index++ {
		for _, child := range children[queue[index]] {
			if seen[child.Alias] {
				continue
			}
			seen[child.Alias] = true
			downstream = append(downstream, child)
			queue = append(queue, child.Alias)
		}
	}
	return downstream
}

func (s *Service) SetEnabled(ctx context.Context, accountID, alias string, enabled bool) error {
	err := s.change(ctx, accountID, "account.ssh.status", map[string]any{"alias": alias, "enabled": enabled}, func(tx *ent.Tx) error {
		item, err := tx.Device.Query().Where(device.AccountIDEQ(accountID), device.AliasEQ(alias)).Only(ctx)
		if err != nil {
			return err
		}
		return setEnabled(ctx, tx, item, enabled)
	})
	if err == nil {
		s.monitor.wake()
	}
	return err
}

func setEnabled(ctx context.Context, tx *ent.Tx, item *ent.Device, enabled bool) error {
	if enabled && item.KeyID == "" {
		return ErrKeyRequired
	}
	if item.Enabled == enabled {
		return nil
	}
	if err := tx.Device.UpdateOneID(item.ID).SetEnabled(enabled).ClearStatusSnapshot().SetStatusCheckedAt(0).AddRevision(1).Exec(ctx); err != nil {
		return err
	}
	return invalidateDependents(ctx, tx, item, false)
}

func invalidateDependents(ctx context.Context, tx *ent.Tx, item *ent.Device, routeChanged bool) error {
	devices, err := tx.Device.Query().Where(device.AccountIDEQ(item.AccountID), device.JumpAliasNEQ("")).
		Select(device.FieldID, device.FieldAlias, device.FieldJumpAlias).All(ctx)
	if err != nil {
		return err
	}
	dependents := downstreamDevices(devices, item.Alias)
	if len(dependents) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(dependents))
	for _, dependent := range dependents {
		ids = append(ids, dependent.ID)
	}
	update := tx.Device.Update().Where(device.AccountIDEQ(item.AccountID), device.IDIn(ids...)).
		ClearStatusSnapshot().SetStatusCheckedAt(0).
		SetCheckedAt(0).SetConnected(false).SetProbeFailure("").SetProbeFailureAlias("").AddRevision(1)
	if routeChanged {
		update.ClearStatusSpec().SetSpecSampledAt(0).SetLastSeenAt(0)
	}
	return update.Exec(ctx)
}

func (s *Service) Delete(ctx context.Context, accountID, alias string) error {
	err := s.change(ctx, accountID, "account.ssh.delete", map[string]any{"alias": alias}, func(tx *ent.Tx) error {
		item, err := tx.Device.Query().Where(device.AccountIDEQ(accountID), device.AliasEQ(alias)).Only(ctx)
		if err != nil {
			return err
		}
		inUse, err := tx.Device.Query().Where(device.AccountIDEQ(accountID), device.JumpAliasEQ(alias)).Exist(ctx)
		if err != nil {
			return err
		}
		if inUse {
			return ErrDeviceInUse
		}
		return tx.Device.DeleteOneID(item.ID).Exec(ctx)
	})
	if err == nil {
		s.monitor.wake()
	}
	return err
}

func (s *Service) ListWithKeys(ctx context.Context, accountID string) ([]*ent.Device, []*ent.SSHKey, error) {
	return s.listSSH(ctx, accountID, true)
}

// SSHConfiguration lists saved settings without generating a default key.
func (s *Service) SSHConfiguration(ctx context.Context, accountID string) ([]*ent.Device, []*ent.SSHKey, error) {
	return s.listSSH(ctx, accountID, false)
}

func (s *Service) listSSH(ctx context.Context, accountID string, ensureDefault bool) ([]*ent.Device, []*ent.SSHKey, error) {
	var devices []*ent.Device
	var keys []*ent.SSHKey
	loadDevices := func(tx *ent.Tx) error {
		var err error
		devices, err = tx.Device.Query().Where(device.AccountIDEQ(accountID)).Order(device.ByAlias()).All(ctx)
		return err
	}
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		var err error
		keys, err = publicKeys(tx.SSHKey.Query(), accountID).All(ctx)
		if err != nil || (ensureDefault && len(keys) == 0) {
			return err
		}
		return loadDevices(tx)
	})
	if err == nil && ensureDefault && len(keys) == 0 {
		err = s.write(ctx, accountID, func(tx *ent.Tx) error {
			var err error
			keys, err = s.ensureKeys(ctx, tx, accountID)
			if err != nil {
				return err
			}
			return loadDevices(tx)
		})
	}
	if err != nil {
		return nil, nil, err
	}
	for _, item := range devices {
		if item.KeyID == "" {
			item.CheckedAt = 0
			item.Connected = false
			item.ProbeFailure = ""
			item.ProbeFailureAlias = ""
		}
	}
	return devices, keys, nil
}

// EnabledAliases exposes the account's enabled SSH workspaces.
func (s *Service) EnabledAliases(ctx context.Context, accountID string) ([]string, error) {
	if !s.SSHEnabled() {
		return nil, nil
	}
	return enabledAliases(ctx, s.DB.Client, accountID)
}

func enabledAliases(ctx context.Context, client *ent.Client, accountID string) ([]string, error) {
	query := client.Device.Query().Where(device.AccountIDEQ(accountID), device.EnabledEQ(true),
		device.KeyIDNEQ(""), device.HasAccountWith(account.DisabledEQ(false)))
	devices, err := query.
		Select(device.FieldAlias, device.FieldJumpAlias).All(ctx)
	if err != nil {
		return nil, err
	}
	var aliases []string
	for _, item := range downstreamDevices(devices, "") {
		aliases = append(aliases, item.Alias)
	}
	slices.Sort(aliases)
	return aliases, nil
}

func (s *Service) target(ctx context.Context, accountID, alias string) (sshclient.Route, error) {
	_, route, err := s.resolve(ctx, accountID, alias, false)
	return route, err
}

func (s *Service) resolve(ctx context.Context, accountID, alias string, allowDisabledTarget bool) (*ent.Device, sshclient.Route, error) {
	if !s.SSHEnabled() {
		return nil, nil, ErrSSHDisabled
	}
	var item *ent.Device
	var route sshclient.Route
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		devices, err := tx.Device.Query().Where(device.AccountIDEQ(accountID),
			device.HasAccountWith(account.DisabledEQ(false))).All(ctx)
		if err != nil {
			return err
		}
		graph := devicesByAlias(devices)
		item = graph[alias]
		if item == nil || (!item.Enabled && !allowDisabledTarget) {
			return &ent.NotFoundError{}
		}
		path, err := connectionPath(graph, alias)
		if err != nil {
			return err
		}
		timeout := s.Settings.Limits().HTTPTimeout
		if transferidle.Owned(ctx) {
			timeout = 0
		}
		for _, hop := range path {
			if !hop.Enabled && hop != item {
				return &sshclient.Error{Stage: "configuration", Alias: hop.Alias, Err: ErrJumpUnavailable}
			}
			next, err := s.endpoint(ctx, tx, hop)
			if errors.Is(err, ErrKeyRequired) {
				return &sshclient.Error{Stage: "configuration", Alias: hop.Alias, Err: err}
			}
			if err != nil {
				return err
			}
			next.ConnectTimeout = timeout
			route = append(route, next)
		}
		return nil
	})
	return item, route, err
}

func (s *Service) endpoint(ctx context.Context, tx *ent.Tx, item *ent.Device) (sshclient.Endpoint, error) {
	if item.KeyID == "" {
		return sshclient.Endpoint{}, ErrKeyRequired
	}
	key, err := tx.SSHKey.Query().Where(sshkey.AccountIDEQ(item.AccountID), sshkey.IDEQ(item.KeyID)).
		Select(sshkey.FieldPrivateKey).Only(ctx)
	if ent.IsNotFound(err) {
		return sshclient.Endpoint{}, ErrKeyRequired
	}
	if err != nil {
		return sshclient.Endpoint{}, err
	}
	private, err := s.key.OpenText(keyScope(item.AccountID, item.KeyID), key.PrivateKey)
	if err != nil {
		return sshclient.Endpoint{}, ErrKeyRequired
	}
	return sshclient.Endpoint{
		Alias: item.Alias, Address: item.Address, Username: item.Username,
		Fingerprint: item.Fingerprint, PrivateKey: []byte(private),
		RememberHost: func(ctx context.Context, fingerprint string) error {
			return s.rememberHostFingerprint(ctx, item, fingerprint)
		},
	}, nil
}

func (s *Service) rememberHostFingerprint(ctx context.Context, item *ent.Device, fingerprint string) error {
	return s.write(ctx, item.AccountID, func(tx *ent.Tx) error {
		current, err := tx.Device.Query().Where(device.AccountIDEQ(item.AccountID), device.IDEQ(item.ID),
			device.RevisionEQ(item.Revision)).Select(device.FieldFingerprint).Only(ctx)
		if ent.IsNotFound(err) {
			return ErrDeviceChanged
		}
		if err != nil {
			return err
		}
		if current.Fingerprint != "" {
			return sshclient.CheckFingerprint(current.Fingerprint, fingerprint)
		}
		return tx.Device.UpdateOneID(item.ID).SetFingerprint(fingerprint).Exec(ctx)
	})
}

func (s *Service) Probe(ctx context.Context, accountID, alias string) (bool, string, string, error) {
	ctx, release, err := beginSSH(ctx, s.sshContext())
	if err != nil {
		return false, "", "", err
	}
	defer release()
	item, route, check := s.resolve(ctx, accountID, alias, true)
	if check != nil {
		var config *sshclient.Error
		if !errors.As(check, &config) {
			return false, "", "", check
		}
	} else {
		probe, cancel := context.WithTimeout(ctx, s.Settings.Limits().HTTPTimeout)
		defer cancel()
		_, close, err := files(probe, route)
		check = err
		if close != nil {
			_ = close()
		}
	}
	if err := ctx.Err(); err != nil {
		return false, "", "", err
	}
	connected := check == nil
	var failure, failureAlias string
	if !connected {
		failure, failureAlias = sshclient.FailureDetails(check)
	}
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		now := time.Now().UnixMilli()
		if !connected && item.Connected && item.CheckedAt > item.LastSeenAt {
			// Preserve a successful check made before last_seen_at was added.
			if err := tx.Device.Update().Where(device.IDEQ(item.ID), device.RevisionEQ(item.Revision),
				device.LastSeenAtLT(item.CheckedAt)).SetLastSeenAt(item.CheckedAt).Exec(ctx); err != nil {
				return err
			}
		}
		update := tx.Device.Update().Where(device.IDEQ(item.ID), device.RevisionEQ(item.Revision)).
			SetCheckedAt(now).SetConnected(connected).
			SetProbeFailure(failure).SetProbeFailureAlias(failureAlias)
		if connected {
			update.SetLastSeenAt(now)
		}
		count, err := update.Save(ctx)
		if err == nil && count == 0 {
			return ErrDeviceChanged
		}
		if err != nil {
			return err
		}
		return recordAdminChange(ctx, tx, accountID, "account.ssh.probe", map[string]any{
			"alias": alias, "connected": connected, "failure": failure, "failure_alias": failureAlias,
		})
	})
	return connected, failure, failureAlias, err
}
