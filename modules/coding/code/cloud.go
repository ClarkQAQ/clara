package coding

import (
	"cmp"
	"context"
	"errors"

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
	} else if (meta.Model == "" || meta.Provider == "") && len(config.Providers) > 0 {
		return unavailableModel{meta.Provider, "", errors.New("choose a model with /model")}, nil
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
	config, err := c.CurrentConfig().RefreshCloud(ctx)
	if err != nil {
		return err
	}
	next, err := c.resolveModel(ctx, &config)
	if err != nil {
		return err
	}
	if err := c.refreshChannels(ctx, config); err != nil {
		return err
	}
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
	if unavailable, ok := c.model.(unavailableModel); ok {
		return unavailable.err
	}
	return nil
}
