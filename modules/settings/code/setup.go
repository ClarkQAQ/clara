package setting

import (
	"context"
	"errors"
	"path/filepath"
	"slices"

	"clara/pkg/util/jsonmerge"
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
	return provider
}

func (c Config) SaveInitial(ctx context.Context, setup InitialConfig) (Config, error) {
	if setup.ProviderID == "" || setup.ModelID == "" || setup.BaseURL == "" {
		return Config{}, errors.New("enter a provider, model and provider URL")
	}
	lock, err := configLock(ctx, c.Home)
	if err != nil {
		return Config{}, err
	}
	defer lock.Close()
	options := c.Options
	options.SkipCloud = true
	current, err := loadWith(ctx, options, c.Home)
	if err != nil {
		return Config{}, err
	}
	if !current.NeedsSetup() || !slices.Equal(current.Sources, c.Sources) {
		return Config{}, errors.New("configuration changed; restart Clara Code to load it")
	}

	modelsPath := filepath.Join(c.Home, "models.json")
	models, modelsData, err := readObject(modelsPath)
	if err != nil {
		return Config{}, err
	}
	providers, ok := models["providers"].(map[string]any)
	if !ok {
		providers = make(map[string]any)
		models["providers"] = providers
	}
	if _, ok := current.Providers[setup.ProviderID]; ok {
		return Config{}, errors.New("provider ID already exists")
	}
	providers[setup.ProviderID] = setup.provider()

	settingsPath := filepath.Join(c.Home, "settings.json")
	settings, settingsData, err := readObject(settingsPath)
	if err != nil {
		return Config{}, err
	}
	base := c.userSettings
	if base == nil {
		base = &settingsSnapshot{}
	}
	base.Lock()
	defer base.Unlock()
	_, conflicts := jsonmerge.Apply(base.base, settings, map[string]any{"model": setup.ModelID, "model_provider": setup.ProviderID})
	if len(conflicts) != 0 {
		return Config{}, errors.New("settings.json changed; restart Clara Code to load it")
	}

	check, err := userConfig(ctx, c.Home, settings)
	if err != nil {
		return Config{}, err
	}
	newProvider, err := decodeConfig(map[string]any{"model_providers": providers}, nil)
	if err != nil {
		return Config{}, err
	}
	check.Providers = newProvider.Providers
	provider := check.Providers[setup.ProviderID]
	provider.APIKey = setup.APIKey
	check.Providers[setup.ProviderID] = provider
	if err := check.validate(); err != nil {
		return Config{}, err
	}
	if _, err := check.Factory(); err != nil {
		return Config{}, err
	}
	if setup.APIKey != "" {
		path := filepath.Join(c.Home, "auth.json")
		auth, raw, err := readObject(path)
		if err != nil {
			return Config{}, err
		}
		keys, ok := auth["providers"].(map[string]any)
		if !ok {
			keys = map[string]any{}
			auth["providers"] = keys
		}
		keys[setup.ProviderID] = map[string]any{"api_key": setup.APIKey}
		if err := writeJSON(ctx, path, raw, auth); err != nil {
			return Config{}, err
		}
	}
	if err := writeJSON(ctx, modelsPath, modelsData, models); err != nil {
		return Config{}, err
	}
	if err := writeJSON(ctx, settingsPath, settingsData, settings); err != nil {
		return Config{}, err
	}
	return loadWith(ctx, c.Options, c.Home)
}
