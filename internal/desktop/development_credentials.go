//go:build desktopdev

package desktop

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

type developmentCredentials string

type developmentSession struct {
	Instance string `json:"instance"`
	Token    string `json:"token"`
}

// DevelopmentCredentials stores the current session in the development profile.
func DevelopmentCredentials(home string) Credentials {
	return developmentCredentials(filepath.Join(home, "development-session.json"))
}

func (c developmentCredentials) read(instance string) (developmentSession, error) {
	instance, err := normalizeInstance(instance)
	if err != nil {
		return developmentSession{}, err
	}
	var session developmentSession
	err = readJSON(string(c), &session)
	if errors.Is(err, fs.ErrNotExist) {
		return developmentSession{}, nil
	}
	if err != nil {
		return developmentSession{}, err
	}
	if session.Instance != instance {
		return developmentSession{}, nil
	}
	return session, nil
}

func (c developmentCredentials) Load(instance string) (string, error) {
	session, err := c.read(instance)
	return session.Token, err
}

func (c developmentCredentials) Save(instance, token string) error {
	instance, err := normalizeInstance(instance)
	if err != nil {
		return err
	}
	return writeJSON(string(c), developmentSession{Instance: instance, Token: token})
}

func (c developmentCredentials) Delete(instance string) error {
	session, err := c.read(instance)
	if err != nil || session.Instance == "" {
		return err
	}
	err = os.Remove(string(c))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
