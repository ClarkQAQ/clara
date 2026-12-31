package coding

import (
	"cmp"
	"context"
	"errors"
	"reflect"

	"clara/internal/selected/coding/code/tools/channels"
	"clara/internal/selected/settings/code"
	"clara/pkg/model"
)

// Keep the session editable when the chosen model is missing. The user can
// sign in or select another provider without losing the conversation.
type unavailableModel struct {
	provider, name string
	err            error
}

func (m unavailableModel) Provider() string { return m.provider }
func (m unavailableModel) Model() string    { return m.name }
func (m unavailableModel) Generate(context.Context, model.Call) (*model.Response, error) {
	return nil, m.err
}
func (m unavailableModel) Stream(context.Context, model.Call) (model.StreamResponse, error) {
	return nil, m.err
}
func (m unavailableModel) GenerateObject(context.Context, model.ObjectCall) (*model.ObjectResponse, error) {
	return nil, m.err
}
func (m unavailableModel) StreamObject(context.Context, model.ObjectCall) (model.ObjectStreamResponse, error) {
	return nil, m.err
}

func (c *Conversation) resolveModel(ctx context.Context, config *setting.Config) (model.LanguageModel, error) {
	meta := c.Store.Meta()
	if config.UsingCloud() {
		name := cmp.Or(meta.Model, config.DefaultModel)
		profile, ok := config.Models[name]
		if !ok {
			if config.CloudError == nil {
				config.CloudError = errors.New("choose a Clara Cloud model with /model")
			}
			return unavailableModel{meta.Provider, name, config.CloudError}, nil
		}
		agent, plan, warning := profile.ResolveEfforts(meta.Effort, meta.PlanEffort)
		if warning != "" || name != meta.Model {
			sel := meta.Selection()
			sel.Model, sel.Effort, sel.PlanEffort = name, agent, plan
			sel.PlanModelDefault = meta.PlanModelDefault || !profile.Allows(model.ReasoningEffort(meta.PlanEffort))
			if err := c.Store.SetResolvedSelection(sel); err != nil {
				return nil, err
			}
			config.CloudWarning = warning
			meta = c.Store.Meta()
		}
	} else if len(config.Providers) > 0 || config.Options.Reload {
		_, configured := config.Models[meta.Model]
		if !configured || meta.Model == "" || meta.Provider == "" || c.Host.Models == nil && config.Connection().BaseURL == "" {
			return unavailableModel{meta.Provider, meta.Model, errors.New("choose a model with /model")}, nil
		}
	}
	h := c.Host
	h.Config = *config
	return h.model(ctx, meta.Model, meta.Effort)
}

func (c *Conversation) RefreshCloud(ctx context.Context) error {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	return c.refreshCloud(ctx)
}

func (c *Conversation) refreshCloud(ctx context.Context) error {
	if c.Session.Active() != nil {
		return errors.New("finish or cancel the current turn before refreshing models")
	}
	config, err := c.catalogConfig(ctx, true)
	if err != nil {
		return err
	}
	return c.installCatalog(ctx, config, true)
}

func (c *Conversation) catalogConfig(ctx context.Context, all bool) (setting.Config, error) {
	cfg := c.CurrentConfig()
	if !cfg.Options.Reload {
		return cfg.RefreshCloud(ctx)
	}
	next, err := cfg.Reload(ctx, c.Workspace.Cwd, c.Workspace.Root)
	if err != nil {
		return setting.Config{}, err
	}
	if !all && cfg.UsingCloud() && cfg.CloudProvider == next.CloudProvider && !cfg.CloudChanged() {
		// A local edit should not wait on Cloud or replace its active catalog.
		next.Providers[cfg.CloudProvider] = cfg.Providers[cfg.CloudProvider]
		cfg.Providers = next.Providers
		return cfg, nil
	}
	return next.ForSession(ctx, c.Store.Meta().Selection(), all)
}

// ReloadCatalog keeps an existing session's selection independent of file defaults.
func (c *Conversation) ReloadCatalog(ctx context.Context, change setting.CatalogChange) error {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	if c.Session.Active() != nil {
		return errors.New("finish or cancel the current turn before refreshing models")
	}
	cfg, err := c.catalogConfig(ctx, false)
	if err != nil {
		return err
	}
	sel := c.Store.Meta().Selection()
	if change.Action == "remove" && change.Replacement != "" && !sel.Cloud && sel.Provider == change.Provider && (change.Kind == "provider" || sel.Model == change.Model) {
		sel.Provider, sel.Model = cmp.Or(change.ReplaceProvider, change.Provider), change.Replacement
		cfg, err = cfg.SelectProvider(sel.Provider)
		if err != nil {
			return err
		}
		profile, ok := cfg.Models[sel.Model]
		if !ok {
			return errors.New("replacement model is unavailable")
		}
		sel.Effort, sel.PlanEffort, _ = profile.ResolveEfforts(sel.Effort, sel.PlanEffort)
		sel.PlanModelDefault = false
		if err := c.Store.SetResolvedSelection(sel); err != nil {
			return err
		}
	}
	return c.installCatalog(ctx, cfg, false)
}

func (c *Conversation) installCatalog(ctx context.Context, config setting.Config, refreshTools bool) error {
	next, err := c.resolveModel(ctx, &config)
	if err != nil {
		return err
	}
	if refreshTools {
		if err := c.refreshChannels(ctx, config); err != nil {
			return err
		}
	} else {
		c.refreshed.Store(&config)
	}
	c.cancelSuggestion()
	c.model = next
	return nil
}

func (c *Conversation) refreshChannels(ctx context.Context, config setting.Config) error {
	catalog, err := channels.New(ctx, config, c.channelServers)
	if err != nil {
		return err
	}
	c.channels.Store(catalog)
	c.refreshed.Store(&config)
	return nil
}

func (c *Conversation) ensureModel(ctx context.Context) error {
	cfg := c.CurrentConfig()
	if cfg.CloudChanged() {
		if cfg.UsingCloud() {
			if err := c.refreshCloud(ctx); err != nil {
				return err
			}
		} else {
			updated, err := cfg.RefreshCloudLogin(ctx)
			if err != nil {
				return err
			}
			if err := c.refreshChannels(ctx, updated); err != nil {
				return err
			}
		}
	}
	if cfg.Options.Reload && !cfg.UsingCloud() && c.Session.Active() == nil {
		next, err := c.catalogConfig(ctx, false)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(next.Providers, c.CurrentConfig().Providers) {
			if err := c.installCatalog(ctx, next, false); err != nil {
				return err
			}
		}
	}
	if unavailable, ok := c.model.(unavailableModel); ok {
		return unavailable.err
	}
	return nil
}
