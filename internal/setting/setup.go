package setting

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/pelletier/go-toml/v2"
)

type InitialConfig struct {
	ProviderID, BaseURL, WireAPI, APIKey, ModelID string
	ContextWindow, MaxOutputTokens                int64
}

func (c Config) NeedsSetup() bool {
	if c.UsingCloud() {
		return false
	}
	for _, p := range c.Providers {
		if p.BaseURL != "" && len(p.Models) != 0 {
			return false
		}
	}
	_, err := c.Factory()
	return err != nil
}

func (setup InitialConfig) provider() map[string]any {
	profile := map[string]any{"id": setup.ModelID}
	if setup.ContextWindow != 0 {
		profile["context_window"] = setup.ContextWindow
	}
	if setup.MaxOutputTokens != 0 {
		profile["max_output_tokens"] = setup.MaxOutputTokens
	}
	provider := map[string]any{
		"base_url": setup.BaseURL,
		"wire_api": setup.WireAPI,
		"models":   map[string]any{setup.ModelID: profile},
	}
	if setup.APIKey != "" {
		provider["api_key"] = setup.APIKey
	}
	return provider
}

func (c Config) SaveInitial(ctx context.Context, setup InitialConfig) (Config, error) {
	path := filepath.Join(c.Home, "config.toml")
	if c.hasConfigFile {
		if !c.NeedsSetup() {
			return Config{}, configAlreadyExists(path)
		}
		return c.addProvider(ctx, setup)
	}
	initial := map[string]any{
		"model":           setup.ModelID,
		"model_provider":  setup.ProviderID,
		"model_providers": map[string]any{setup.ProviderID: setup.provider()},
	}
	body, err := toml.Marshal(initial)
	if err != nil {
		return Config{}, errors.New("could not encode initial configuration")
	}
	loaded, err := loadWith(ctx, c.Options, c.Home, initial)
	if err != nil {
		return Config{}, err
	}
	if _, err := loaded.Factory(); err != nil {
		return Config{}, err
	}
	if err := writeInitial(ctx, path, body); err != nil {
		return Config{}, err
	}
	return loaded, nil
}

func configAlreadyExists(path string) error {
	return fmt.Errorf("configuration %s already exists; restart Clara Code to load it", path)
}

func writeInitial(ctx context.Context, path string, body []byte) error {
	return editUserConfig(ctx, filepath.Dir(path), func(_ Config, existing []byte) ([]byte, error) {
		if existing != nil {
			return nil, configAlreadyExists(path)
		}
		return body, nil
	})
}

func (c Config) addProvider(ctx context.Context, s InitialConfig) (Config, error) {
	if s.ModelID == "" || s.BaseURL == "" {
		return Config{}, errors.New("enter a model and provider URL")
	}
	err := editUserConfig(ctx, c.Home, func(user Config, body []byte) ([]byte, error) {
		if _, ok := user.Providers[s.ProviderID]; ok {
			return nil, errors.New("provider ID already exists")
		}
		rows, err := toml.Marshal(map[string]any{"model_providers": map[string]any{s.ProviderID: s.provider()}})
		if err != nil {
			return nil, errors.New("could not encode model provider")
		}
		rows = bytes.TrimPrefix(rows, []byte("[model_providers]\n"))
		next, err := updateRootStrings(body, map[string]string{"model_provider": s.ProviderID, "model": s.ModelID})
		if err != nil {
			return nil, err
		}
		eol := lineEnding(body)
		next = append(next, eol...)
		next = append(next, bytes.ReplaceAll(rows, []byte("\n"), eol)...)
		return next, nil
	})
	if err != nil {
		return Config{}, err
	}
	return loadWith(ctx, c.Options, c.Home, nil)
}
