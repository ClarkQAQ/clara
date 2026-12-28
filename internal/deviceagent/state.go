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

	"clara/internal/filelock"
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

func cloudFile(home, name string) string {
	return filepath.Join(home, "cloud", name)
}

func lockSession(ctx context.Context, home string) (*os.File, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if err := os.MkdirAll(cloudFile(home, ""), 0700); err != nil {
		return nil, false, err
	}
	path := cloudFile(home, "login.lock")
	lock, err := filelock.Try(path)
	if !errors.Is(err, filelock.ErrBusy) {
		return lock, false, err
	}
	lock, err = filelock.Acquire(ctx, path)
	return lock, true, err
}

// ReadSession never creates a home, waits for a browser, or starts a device.
func ReadSession(home string) (Session, error) {
	body, err := os.ReadFile(cloudFile(home, "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return Session{}, nil
	}
	var session Session
	if err == nil {
		err = json.Unmarshal(body, &session)
	}
	if err == nil && (session.Device == "" || (session.Token == "") != (session.Account == "") ||
		(session.Token != "" && session.Instance == "")) {
		err = errors.New("incomplete Cloud session")
	}
	if err == nil && session.Instance != "" {
		session.Instance, err = normalizeInstance(session.Instance)
	}
	if err != nil {
		return Session{}, fmt.Errorf("load Cloud session: %w", err)
	}
	return session, nil
}

func saveSession(home string, next Session) error {
	file, err := os.CreateTemp(cloudFile(home, ""), ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := errors.Join(json.NewEncoder(file).Encode(next), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), cloudFile(home, "state.json"))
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
	err = saveSession(home, Session{Device: current.Device, Instance: current.Instance})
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
