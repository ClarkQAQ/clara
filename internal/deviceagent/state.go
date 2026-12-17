package deviceagent

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"clara/internal/filelock"
)

type configuration struct {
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

// Open holds the installation lock until Close, including while signed out.
func Open(home string) (*Agent, error) {
	if err := os.MkdirAll(home, 0700); err != nil {
		return nil, err
	}
	lock, err := filelock.Try(filepath.Join(home, "agent.lock"))
	if err != nil {
		return nil, err
	}
	a := &Agent{path: filepath.Join(home, "state.json"), lock: lock}
	body, err := os.ReadFile(a.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		err = a.save(configuration{Device: randomKey()})
	case err == nil:
		err = json.Unmarshal(body, &a.config)
		if err == nil && (a.config.Device == "" || (a.config.Token == "") != (a.config.Account == "") ||
			(a.config.Token != "" && a.config.Instance == "")) {
			err = errors.New("incomplete device configuration")
		}
		if err == nil && a.config.Instance != "" {
			a.config.Instance, err = normalizeInstance(a.config.Instance)
		}
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("load device configuration: %w", err), lock.Close())
	}
	return a, nil
}

func (a *Agent) Close() error {
	return a.lock.Close()
}

func (a *Agent) save(next configuration) error {
	file, err := os.CreateTemp(filepath.Dir(a.path), ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := errors.Join(json.NewEncoder(file).Encode(next), file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), a.path); err != nil {
		return err
	}
	a.config = next
	return nil
}
