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

	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/tool"
	corefs "clara-code/pkg/tool/fs"
	"clara-code/pkg/tool/fs/sftp"
	"golang.org/x/crypto/ssh"
)

var ErrInvalid = errors.New("invalid device configuration")

var aliasPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

type Service struct {
	DB         *db.Store
	privateKey []byte
	signer     ssh.Signer
}

func New(database *db.Store, encoded string) (*Service, error) {
	s := &Service{DB: database.For(db.Devices)}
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

func (s *Service) Put(ctx context.Context, value query.Device) error {
	if !aliasPattern.MatchString(value.Alias) {
		return fmt.Errorf("%w: invalid device alias", ErrInvalid)
	}
	if value.Enabled == 0 && value.Address == "" {
		_, err := s.DB.ExecContext(ctx, "UPDATE devices SET enabled=0 WHERE account_id=? AND alias=?", value.AccountID, value.Alias)
		return err
	}
	host, portText, err := net.SplitHostPort(value.Address)
	port, portErr := strconv.Atoi(portText)
	key, keyErr := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(value.Fingerprint, "SHA256:"))
	if err != nil || host == "" || portErr != nil || port < 1 || port > 65535 || value.Username == "" ||
		len(value.Username) > 128 || !strings.HasPrefix(value.Fingerprint, "SHA256:") || keyErr != nil || len(key) != 32 {
		return fmt.Errorf("%w: provide host:port, username and a trusted SHA256 host fingerprint", ErrInvalid)
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO devices(account_id,alias,address,username,fingerprint,enabled) VALUES(?,?,?,?,?,?)
	ON CONFLICT(account_id,alias) DO UPDATE SET address=excluded.address,username=excluded.username,
	fingerprint=excluded.fingerprint,enabled=excluded.enabled,checked_at=0,connected=0`, value.AccountID, value.Alias, value.Address, value.Username, value.Fingerprint, value.Enabled)
	return err
}

func (s *Service) List(ctx context.Context, account string) ([]query.Device, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT account_id,alias,address,username,fingerprint,enabled,checked_at,connected FROM devices WHERE account_id=? ORDER BY alias", account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []query.Device
	for rows.Next() {
		var value query.Device
		if err := rows.Scan(&value.AccountID, &value.Alias, &value.Address, &value.Username, &value.Fingerprint, &value.Enabled, &value.CheckedAt, &value.Connected); err != nil {
			return nil, err
		}
		list = append(list, value)
	}
	return list, rows.Err()
}

// EnabledAliases exposes only the workspace names the account's Clara can use.
func (s *Service) EnabledAliases(ctx context.Context, account string) ([]string, error) {
	if s == nil || s.signer == nil {
		return nil, nil
	}
	devices, err := s.List(ctx, account)
	if err != nil {
		return nil, err
	}
	var aliases []string
	for _, device := range devices {
		if device.Enabled != 0 {
			aliases = append(aliases, device.Alias)
		}
	}
	return aliases, nil
}

func (s *Service) target(ctx context.Context, account, alias string) (query.Device, ssh.HostKeyCallback, error) {
	if s == nil || s.signer == nil {
		return query.Device{}, nil, fmt.Errorf("deployment SSH key is unavailable")
	}
	value, err := s.DB.Q.Device(ctx, query.DeviceParams{AccountID: account, Alias: alias})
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
	item, err := s.DB.Q.Device(ctx, query.DeviceParams{AccountID: account, Alias: alias})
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
	_, err = s.DB.ExecContext(ctx, `UPDATE devices SET checked_at=?,connected=? WHERE account_id=? AND alias=? AND enabled=1 AND address=? AND fingerprint=? AND username=?`,
		time.Now().UnixMilli(), up, account, alias, item.Address, item.Fingerprint, item.Username)
	return up, err
}
