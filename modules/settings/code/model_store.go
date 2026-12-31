package setting

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"clara/internal/selected/devices/code"
	"clara/pkg/appwire"
)

func cachedModels(home string, session deviceagent.Session) appwire.CloudCatalog {
	return cachedCatalog[appwire.CloudCatalog](home, session, "models-store.json")
}

func saveModels(ctx context.Context, home string, session deviceagent.Session, catalog appwire.CloudCatalog) error {
	return saveCatalog(ctx, home, session, "models-store.json", catalog)
}

// Each catalog file contains only public metadata for the active account.
type catalogStore[T any] struct {
	Instance string `json:"instance"`
	Account  string `json:"account_id"`
	Catalog  T      `json:"catalog"`
}

func cachedCatalog[T any](home string, session deviceagent.Session, name string) T {
	body, err := os.ReadFile(filepath.Join(deviceagent.CloudDir(home), name))
	var entry catalogStore[T]
	if err == nil && json.Unmarshal(body, &entry) == nil && session.Token != "" && entry.Account == session.Account && entry.Instance == session.Instance {
		return entry.Catalog
	}
	var empty T
	return empty
}

func saveCatalog[T any](ctx context.Context, home string, session deviceagent.Session, name string, catalog T) error {
	lock, err := configLock(ctx, deviceagent.CloudDir(home))
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := (cloudClient{home, session}).check(); err != nil {
		return err
	}
	path := filepath.Join(deviceagent.CloudDir(home), name)
	body, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeJSON(ctx, path, body, catalogStore[T]{Instance: session.Instance, Account: session.Account, Catalog: catalog})
}
