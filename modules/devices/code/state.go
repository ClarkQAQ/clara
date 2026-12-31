package deviceagent

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"clara/pkg/util/filelock"
)

// Session is the Cloud sign-in shared by all Clara Code processes in one home.
type Session struct {
	Device   string `json:"device_id"`
	Instance string `json:"instance,omitempty"`
	Account  string `json:"account_id,omitempty"`
	Token    string `json:"token,omitempty"`
}

func randomKey() string {
	var value [32]byte
	rand.Read(value[:])
	return base64.RawURLEncoding.EncodeToString(value[:])
}

// CloudDir holds generated catalogs and coordination locks, separate from local settings.
func CloudDir(home string) string {
	return filepath.Join(home, "cloud")
}

func sessionFile(home string) string {
	return filepath.Join(home, "cloud.json")
}

func lockSession(ctx context.Context, home string) (*os.File, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if err := os.MkdirAll(CloudDir(home), 0700); err != nil {
		return nil, false, err
	}
	path := filepath.Join(CloudDir(home), "login.lock")
	lock, err := filelock.Try(path)
	if !errors.Is(err, filelock.ErrBusy) {
		return lock, false, err
	}
	lock, err = filelock.Acquire(ctx, path)
	return lock, true, err
}

// ReadSession never creates a home, waits for a browser, or starts a device.
func ReadSession(home string) (Session, error) {
	body, err := os.ReadFile(sessionFile(home))
	if errors.Is(err, os.ErrNotExist) {
		return Session{}, nil
	}
	var session Session
	if err == nil {
		err = json.Unmarshal(body, &session)
	}
	if err != nil {
		return Session{}, fmt.Errorf("load Cloud session: %w", err)
	}
	if session == (Session{}) {
		return Session{}, nil
	}
	if session.Device == "" || (session.Token == "") != (session.Account == "") ||
		(session.Token != "" && session.Instance == "") {
		err = errors.New("incomplete Cloud session")
	}
	if err == nil && session.Instance != "" {
		session.Instance, err = NormalizeInstance(session.Instance)
	}
	if err != nil {
		return Session{}, fmt.Errorf("load Cloud session: %w", err)
	}
	return session, nil
}

func saveSession(ctx context.Context, home string, next Session) error {
	lock, err := filelock.Acquire(ctx, filepath.Join(CloudDir(home), "config.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	path := sessionFile(home)
	body, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	return filelock.Replace(ctx, path, body, append(data, '\n'))
}

// Invalidate discards only the credential that Cloud actually rejected.
func Invalidate(ctx context.Context, home, token string) error {
	_, err := invalidate(ctx, home, token)
	return err
}

func invalidate(ctx context.Context, home, token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	lock, _, err := lockSession(ctx, home)
	if err != nil {
		return false, err
	}
	defer lock.Close()
	current, err := ReadSession(home)
	if err != nil || current.Token != token {
		return false, err
	}
	err = saveSession(ctx, home, Session{Device: current.Device, Instance: current.Instance})
	return err == nil, err
}

// Logout clears local access even when Cloud cannot be reached.
func Logout(ctx context.Context, home string) error {
	current, err := ReadSession(home)
	if err != nil || current.Token == "" {
		return err
	}
	_, err = logoutSession(ctx, home, current)
	return err
}

// A delayed sign-out must not clear a newer login from another process.
func logoutSession(ctx context.Context, home string, current Session) (bool, error) {
	if cleared, err := invalidate(ctx, home, current.Token); err != nil || !cleared {
		return false, err
	}
	if err := revoke(ctx, current); err != nil {
		return true, fmt.Errorf("signed out locally, could not revoke the Cloud session: %w", err)
	}
	return true, nil
}
