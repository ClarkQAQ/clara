package device

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/device"
	"clara-cloud/internal/db/entstore"
	"clara-code/pkg/tool"
	corefs "clara-code/pkg/tool/fs"
	"clara-code/pkg/tool/fs/sftp"
	"golang.org/x/crypto/ssh"
)

var ErrInvalid = errors.New("invalid device configuration")

var aliasPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

type Service struct {
	DB         *entstore.Store
	privateKey []byte
	signer     ssh.Signer
}

type Config struct {
	AccountID, Alias, Address, Username, Fingerprint string
	Enabled                                          bool
}

func New(database *entstore.Store, encoded string) (*Service, error) {
	s := &Service{DB: database}
	if encoded == "" {
		return s, nil
	}
	var err error
	s.privateKey, err = base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("invalid SSH private key encoding")
	}
	s.signer, err = ssh.ParsePrivateKey(s.privateKey)
	if err != nil {
		return nil, fmt.Errorf("invalid SSH private key")
	}
	return s, nil
}

func (s *Service) PublicKey() string {
	if s.signer == nil {
		return ""
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.signer.PublicKey())))
}

func (s *Service) Put(ctx context.Context, value Config) error {
	if !aliasPattern.MatchString(value.Alias) {
		return fmt.Errorf("%w: invalid device alias", ErrInvalid)
	}
	if !value.Enabled && value.Address == "" {
		return s.DB.Device.Update().Where(device.AccountIDEQ(value.AccountID), device.AliasEQ(value.Alias)).
			SetEnabled(false).Exec(ctx)
	}
	host, portText, err := net.SplitHostPort(value.Address)
	port, portErr := strconv.Atoi(portText)
	key, keyErr := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(value.Fingerprint, "SHA256:"))
	if err != nil || host == "" || portErr != nil || port < 1 || port > 65535 || value.Username == "" ||
		len(value.Username) > 128 || !strings.HasPrefix(value.Fingerprint, "SHA256:") || keyErr != nil || len(key) != 32 {
		return fmt.Errorf("%w: provide host:port, username and a trusted SHA256 host fingerprint", ErrInvalid)
	}
	return s.DB.Device.Create().SetAccountID(value.AccountID).SetAlias(value.Alias).
		SetAddress(value.Address).SetUsername(value.Username).SetFingerprint(value.Fingerprint).SetEnabled(value.Enabled).
		OnConflictColumns(device.FieldAccountID, device.FieldAlias).Update(func(update *ent.DeviceUpsert) {
		update.SetAddress(value.Address).SetUsername(value.Username).SetFingerprint(value.Fingerprint).
			SetEnabled(value.Enabled).SetCheckedAt(0).SetConnected(false)
	}).Exec(ctx)
}

func (s *Service) List(ctx context.Context, account string) ([]*ent.Device, error) {
	return s.DB.Device.Query().Where(device.AccountIDEQ(account)).Order(device.ByAlias()).All(ctx)
}

// EnabledAliases exposes only the workspace names the account's Clara can use.
func (s *Service) EnabledAliases(ctx context.Context, account string) ([]string, error) {
	if s == nil || s.signer == nil {
		return nil, nil
	}
	devices, err := s.DB.Device.Query().Where(device.AccountIDEQ(account), device.EnabledEQ(true)).
		Order(device.ByAlias()).Select(device.FieldAlias).All(ctx)
	if err != nil {
		return nil, err
	}
	var aliases []string
	for _, device := range devices {
		aliases = append(aliases, device.Alias)
	}
	return aliases, nil
}

func (s *Service) enabled(ctx context.Context, account, alias string) (*ent.Device, error) {
	return s.DB.Device.Query().Where(device.AccountIDEQ(account), device.AliasEQ(alias), device.EnabledEQ(true)).Only(ctx)
}

func (s *Service) target(ctx context.Context, account, alias string) (*ent.Device, ssh.HostKeyCallback, error) {
	if s == nil || s.signer == nil {
		return nil, nil, fmt.Errorf("deployment SSH key is unavailable")
	}
	value, err := s.enabled(ctx, account, alias)
	if err != nil {
		return value, nil, err
	}
	verify := func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if ssh.FingerprintSHA256(key) != value.Fingerprint {
			return fmt.Errorf("SSH host key does not match the trusted fingerprint")
		}
		return nil
	}
	return value, verify, nil
}

func (s *Service) Runner(ctx context.Context, account, alias string) (tool.Runner, error) {
	value, verify, err := s.target(ctx, account, alias)
	if err != nil {
		return nil, err
	}
	return tool.NewSSH(tool.SSHConfig{Address: value.Address, User: value.Username, PrivateKey: s.privateKey, HostKeyCallback: verify, Timeout: 10 * time.Second})
}

func (s *Service) Files(ctx context.Context, account, alias string) (corefs.FS, func() error, error) {
	value, verify, err := s.target(ctx, account, alias)
	if err != nil {
		return nil, nil, err
	}
	files, err := sftp.Dial(ctx, sftp.Config{Address: value.Address, User: value.Username, PrivateKey: s.privateKey, HostKeyCallback: verify, Root: "/", Timeout: 10 * time.Second})
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = files.Close() })
	return files, func() error { stop(); return files.Close() }, nil
}

func (s *Service) Probe(ctx context.Context, account, alias string) (bool, error) {
	item, err := s.enabled(ctx, account, alias)
	if err != nil {
		return false, err
	}
	probe, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	_, close, check := s.Files(probe, account, alias)
	if close != nil {
		_ = close()
	}
	up := check == nil
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	err = s.DB.Device.Update().Where(device.IDEQ(item.ID), device.AccountIDEQ(account),
		device.AliasEQ(alias), device.EnabledEQ(true), device.AddressEQ(item.Address),
		device.FingerprintEQ(item.Fingerprint), device.UsernameEQ(item.Username)).
		SetCheckedAt(time.Now().UnixMilli()).SetConnected(up).Exec(ctx)
	return up, err
}
