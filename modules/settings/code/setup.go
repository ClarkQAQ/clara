package setting

import (
	"context"
	"errors"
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

func (c Config) SaveInitial(ctx context.Context, setup InitialConfig) (Config, error) {
	if setup.ProviderID == "" || setup.ModelID == "" || setup.BaseURL == "" {
		return Config{}, errors.New("enter a provider, model and provider URL")
	}
	catalog, err := c.OpenCatalog(ctx, false)
	if err != nil {
		return Config{}, err
	}
	profile := map[string]any{"id": setup.ModelID}
	if setup.ContextWindow != 0 {
		profile["context_window"] = setup.ContextWindow
	}
	if setup.MaxOutputTokens != 0 {
		profile["max_output_tokens"] = setup.MaxOutputTokens
	}
	change := CatalogChange{
		Kind: "provider", Action: "add", Provider: setup.ProviderID,
		Fields: map[string]any{"base_url": setup.BaseURL, "wire_api": setup.WireAPI},
		Models: map[string]map[string]any{setup.ModelID: profile}, Default: setup.ModelID,
		Initial: true,
	}
	if setup.APIKey != "" {
		change.APIKey = &setup.APIKey
	}
	if err := catalog.Apply(ctx, change); err != nil {
		return Config{}, err
	}
	return loadWith(ctx, c.Options, c.Home)
}
