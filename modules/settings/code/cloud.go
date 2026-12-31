package setting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"strings"

	"clara/internal/selected/devices/code"
	"clara/pkg/appwire"
	"clara/pkg/model"
	"clara/pkg/util/httputil"
)

const CloudProviderID = "clara-cloud"

var ErrCloudLogin = errors.New("sign in to Clara Cloud with /cloud login or clara-code login")
var errCloudChanged = errors.New("the Clara Cloud login changed, refresh the model list")

func cloudID(name string) bool {
	return strings.TrimLeft(name, "@") == CloudProviderID
}

func (c Config) virtualProvider(id string) bool {
	_, local := c.Providers[id]
	return cloudID(id) && (!local || id == c.CloudProvider)
}

func (c Config) UsingCloud() bool {
	return c.CloudProvider != "" && c.ModelProvider == c.CloudProvider
}

func (c Config) availableCloudID(preferred string) string {
	if !cloudID(preferred) {
		preferred = CloudProviderID
	}
	for !c.virtualProvider(preferred) {
		preferred = "@" + preferred
	}
	return preferred
}

func (c Config) CloudLoggedIn() bool { return c.cloudSession.Token != "" }

func (c Config) CloudChanged() bool {
	if c.Home == "" || c.Options.SkipCloud {
		return false
	}
	current, err := deviceagent.ReadSession(c.Home)
	return err != nil || c.cloudSession != current
}

func (c Config) RefreshCloud(ctx context.Context) (Config, error) {
	if c.Options.SkipCloud || c.Home == "" {
		return c, nil
	}
	return c.loadCloud(ctx, true)
}

// Load the catalog only for a Cloud session or an explicit model listing.
// A local session must remain usable while its Cloud instance is offline.
func (c Config) loadCloud(ctx context.Context, fetch bool) (Config, error) {
	c.Providers = maps.Clone(c.Providers)
	if c.Providers == nil {
		c.Providers = make(map[string]Provider)
	}
	id := c.CloudProvider
	if id != "" {
		delete(c.Providers, id)
	}
	c.CloudProvider, c.CloudWarning = "", ""
	c.cloudSession, c.CloudError = deviceagent.ReadSession(c.Home)
	if c.virtualProvider(c.ModelProvider) {
		id = c.ModelProvider
	} else if !c.CloudLoggedIn() {
		return c, nil
	}
	id = c.availableCloudID(id)
	c.CloudProvider = id
	if c.ModelProvider == "" && len(c.Providers) == 0 {
		c.ModelProvider = id
	}
	var catalog appwire.CloudCatalog
	if c.CloudError == nil {
		switch {
		case !c.CloudLoggedIn():
			c.CloudError = ErrCloudLogin
		case fetch:
			catalog, c.CloudError = FetchCloudCatalog(c.Timeouts.Context(ctx), c.Home, c.cloudSession)
			if ctx.Err() != nil {
				return Config{}, ctx.Err()
			}
			if errors.Is(c.CloudError, ErrCloudLogin) {
				c.cloudSession.Token, c.cloudSession.Account = "", ""
			}
			if c.CloudError == nil && len(catalog.Models) == 0 {
				c.CloudError = errors.New("no Clara Cloud models available")
			}
		case c.ModelProvider != id:
			catalog = cachedModels(c.Home, c.cloudSession)
		}
	}
	p := Provider{Name: "Clara Cloud", WireAPI: "responses", Models: make(map[string]Model)}
	if c.cloudSession.Instance != "" {
		origin, _ := url.Parse(c.cloudSession.Instance)
		p.Name += " · " + origin.Host
		p.BaseURL = c.cloudSession.Instance + "/api/desktop"
	}
	for i, item := range catalog.Models {
		m := Model{
			ID: item.Alias, DisplayName: item.DisplayName, Priority: i,
			AllRequestsPrompt: item.AllRequestsPrompt, AgentPrompt: item.AgentPrompt,
			ReplayReasoning: item.ReplayReasoning,
			ContextWindow:   item.ContextWindow, MaxOutputTokens: item.MaxOutputTokens,
			cloudCompaction: item.Compaction, CloudLimits: item.Limits, InputModalities: append([]string{}, item.Modalities...),
			SupportedReasoningLevels: []model.ReasoningEffort{}, ReasoningLabels: make(map[string]string),
		}
		for _, level := range item.ReasoningLevels {
			m.SupportedReasoningLevels = append(m.SupportedReasoningLevels, model.ReasoningEffort(level.Level))
			m.ReasoningLabels[level.Level] = level.DisplayName
		}
		p.Models[item.Alias] = m
	}
	c.Providers[id] = p
	if c.ModelProvider != id {
		return c, nil
	}
	if c.DefaultModel == "" {
		c.DefaultModel = catalog.DefaultAlias
	}
	if m, ok := p.Models[c.DefaultModel]; ok {
		c.CloudPlanDefault = !m.Allows(c.PlanEffort)
		agent, plan, warning := m.ResolveEfforts(string(c.ReasoningEffort), string(c.PlanEffort))
		c.ReasoningEffort, c.PlanEffort, c.CloudWarning = model.ReasoningEffort(agent), model.ReasoningEffort(plan), warning
	} else if fetch && c.CloudError == nil {
		c.CloudError = fmt.Errorf("the Clara Cloud model %q is unavailable, choose a model with /model", c.DefaultModel)
	}
	return c.SelectProvider(id)
}

func (m Model) ResolveEfforts(agent, plan string) (string, string, string) {
	var reset []string
	if !m.Allows(model.ReasoningEffort(agent)) {
		reset = append(reset, "Agent")
		agent = string(m.DefaultReasoningLevel)
	}
	if !m.Allows(model.ReasoningEffort(plan)) {
		reset = append(reset, "Plan")
		plan = string(m.DefaultReasoningLevel)
	}
	if len(reset) == 0 {
		return agent, plan, ""
	}
	return agent, plan, strings.Join(reset, " and ") + " reasoning level unavailable. Using the model default."
}

func FetchCloudCatalog(ctx context.Context, home string, session deviceagent.Session) (appwire.CloudCatalog, error) {
	var catalog appwire.CloudCatalog
	ctx, cancel := context.WithTimeout(ctx, deviceagent.RequestTimeout(ctx))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, session.Instance+"/api/desktop/models", nil)
	if err != nil {
		return catalog, err
	}
	resp, err := (cloudClient{home, session}).Do(req)
	if err != nil {
		return catalog, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return catalog, fmt.Errorf("fetch Cloud model list: %s", resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(&catalog); err != nil {
		return appwire.CloudCatalog{}, fmt.Errorf("fetch Cloud model list: %w", err)
	}
	if err := saveModels(ctx, home, session, catalog); err != nil {
		if errors.Is(err, errCloudChanged) || errors.Is(err, ErrCloudLogin) || ctx.Err() != nil {
			return appwire.CloudCatalog{}, err
		}
		slog.Warn("Could not save Cloud model catalog", "error", err)
	}
	return catalog, nil
}

type cloudClient struct {
	home    string
	session deviceagent.Session
}

func (c cloudClient) check() error {
	current, err := deviceagent.ReadSession(c.home)
	if err != nil {
		return err
	}
	if current.Token == "" {
		return ErrCloudLogin
	}
	if current != c.session {
		return errCloudChanged
	}
	return nil
}

func (c cloudClient) Do(req *http.Request) (*http.Response, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+c.session.Token)
	suggestion := model.SuggestionRequestFrom(req.Context())
	if suggestion != nil {
		if suggestion.Predict {
			req.Header.Set(appwire.PromptSuggestionHeader, "predict")
			req.Header.Set(appwire.SuggestionRouteHeader, suggestion.Route)
		} else {
			req.Header.Set(appwire.PromptSuggestionHeader, "source")
		}
	}
	resp, err := httputil.Client(0).Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized && resp.Header.Get("Clara-Error-Code") == "login_required" {
		resp.Body.Close()
		return nil, errors.Join(ErrCloudLogin, deviceagent.Invalidate(req.Context(), c.home, c.session.Token))
	}
	if resp.StatusCode == http.StatusRequestEntityTooLarge && resp.Header.Get("Clara-Error-Code") == "request_too_large" {
		defer resp.Body.Close()
		var rejection struct{ Error struct{ Message string } }
		if json.NewDecoder(resp.Body).Decode(&rejection) == nil && rejection.Error.Message != "" {
			return nil, errors.New(rejection.Error.Message)
		}
		return nil, errors.New("the model request exceeds the Clara Cloud request size limit")
	}
	if suggestion != nil && !suggestion.Predict {
		suggestion.Route = resp.Header.Get(appwire.SuggestionRouteHeader)
	}
	resp.Body = cloudBody{resp.Body, c}
	return resp, nil
}

type cloudBody struct {
	io.ReadCloser
	client cloudClient
}

func (b cloudBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if changed := b.client.check(); changed != nil {
		return 0, changed
	}
	return n, err
}

// ForSession resolves the persisted source before opening the model. A session
// can refer to Cloud even when the user default is local or the user signed out.
func (c Config) ForSession(ctx context.Context, selection appwire.Selection, listAll bool) (Config, error) {
	provider, alias := selection.Provider, selection.Model
	if provider != "" && !c.Options.SkipCloud {
		if selection.Cloud {
			c.ModelProvider = c.availableCloudID(provider)
			c.DefaultModel = alias
			c.ReasoningEffort, c.PlanEffort = model.ReasoningEffort(selection.Effort), model.ReasoningEffort(selection.PlanEffort)
		} else {
			p, found := c.Providers[provider]
			if !found || provider == c.CloudProvider {
				// Keep the old local identity separate from a virtual Cloud
				// provider that may now be using its ID.
				c.Providers = maps.Clone(c.Providers)
				if c.Providers == nil {
					c.Providers = map[string]Provider{}
				}
				c.Providers[provider] = Provider{}
				if provider == c.CloudProvider {
					c.CloudProvider = ""
					c.CloudProvider = c.availableCloudID(provider)
					c.Providers[c.CloudProvider] = p
				}
			} else if alias != "" && (p.Models == nil || p.implicitModels) {
				// Older providers used only the root model key. An explicit
				// models object, even an empty one, is authoritative.
				c.Providers = maps.Clone(c.Providers)
				models := map[string]Model{alias: {}}
				maps.Copy(models, p.Models)
				p.Models = models
				c.Providers[provider] = p
			}
			var err error
			c, err = c.SelectProvider(provider)
			if err != nil {
				return Config{}, err
			}
		}
	}
	if listAll || c.virtualProvider(c.ModelProvider) || c.ModelProvider == "" && c.CloudLoggedIn() {
		return c.RefreshCloud(ctx)
	}
	return c, nil
}
