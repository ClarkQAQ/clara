package setting

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"clara/pkg/model"
	"clara/pkg/model/provider"
)

func resolveHeaders(literal, env map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range literal {
		out[k] = v
	}
	for k, name := range env {
		if v := os.Getenv(name); v != "" {
			out[k] = v
		}
	}
	return out
}
func (c Config) Connection() Provider {
	if p, ok := c.Providers[c.ModelProvider]; ok {
		return p
	}
	// Programmatic hosts may supply resolved connection values directly.
	return Provider{BaseURL: c.Endpoint, WireAPI: c.Protocol, APIKey: c.APIKey, Models: c.Models}
}
func (p Provider) requestClient(name string) requestClient {
	profile := p.Models[name]
	wait, idle := p.RequestTimeoutMS, p.StreamIdleTimeoutMS
	waitSource, idleSource := "provider.request_timeout_ms", "provider.stream_idle_timeout_ms"
	if profile.RequestTimeoutMS != nil {
		wait, idle = profile.RequestTimeoutMS, nil
		waitSource = "model.request_timeout_ms"
	}
	if profile.StreamIdleTimeoutMS != nil {
		idle = profile.StreamIdleTimeoutMS
		idleSource = "model.stream_idle_timeout_ms"
	}
	duration := 10 * time.Minute
	if wait != nil {
		duration = time.Duration(*wait) * time.Millisecond
	}
	client := requestClient{timeout: duration, idle: duration, waitSource: waitSource, idleSource: waitSource}
	if idle != nil {
		client.idle = time.Duration(*idle) * time.Millisecond
		client.idleSource = idleSource
	}
	return client
}

func (c Config) Factory() (func(context.Context, string) (model.LanguageModel, error), error) {
	p := c.Connection()
	if c.UsingCloud() && c.CloudError != nil {
		return nil, c.CloudError
	}
	if p.BaseURL == "" || c.DefaultModel == "" {
		return nil, errors.New("configure model, model_provider and model_providers.<id>.base_url, or use --demo")
	}
	api := provider.APIResponses
	switch p.WireAPI {
	case "", "responses":
	case "completions":
		api = provider.APIChatCompletions
	default:
		return nil, errors.New("wire_api must be responses or completions")
	}
	key := p.APIKey
	if key == "" && len(c.Providers) == 0 {
		key = os.Getenv("CLARA_CODE_API_KEY")
	}
	reasoningModels := []string{c.DefaultModel}
	for name, profile := range p.Models {
		if profile.ID != "" {
			name = profile.ID
		}
		reasoningModels = append(reasoningModels, name)
	}
	slices.Sort(reasoningModels)
	transport := provider.WithHTTPClient(p.requestClient(c.DefaultModel))
	if c.UsingCloud() {
		transport = provider.WithHTTPClient(cloudClient{c.Home, c.cloudSession})
	}
	client, err := provider.New(provider.WithBaseURL(p.BaseURL), provider.WithAPI(api), provider.WithAPIKey(key), provider.WithHeaders(resolveHeaders(p.HTTPHeaders, p.EnvHTTPHeaders)), provider.WithReasoningModels(reasoningModels...), transport)
	if err != nil {
		return nil, errors.New("invalid provider connection settings")
	}
	return client.LanguageModel, nil
}
func (c Config) Redact(text string) string {
	keys := []string{c.cloudSession.Token, c.APIKey, os.Getenv("CLARA_CODE_API_KEY"), os.Getenv("CLARA_CORE_API_KEY"), c.Tools.WebSearch.apiKey()}
	for _, ch := range c.Tools.Channels {
		keys = append(keys, ch.APIKey)
	}
	providers := []Provider{c.Connection()}
	for _, p := range c.Providers {
		providers = append(providers, p)
	}
	for _, p := range providers {
		keys = append(keys, p.APIKey)
		for _, v := range resolveHeaders(p.HTTPHeaders, p.EnvHTTPHeaders) {
			keys = append(keys, v)
		}
	}
	for _, m := range c.MCP {
		for _, v := range resolveHeaders(m.Headers, m.EnvHeaders) {
			keys = append(keys, v)
		}
		for _, v := range m.Env {
			keys = append(keys, v)
		}
	}
	for _, a := range c.ACP {
		for _, v := range a.Env {
			keys = append(keys, v)
		}
	}
	slices.SortFunc(keys, func(a, b string) int { return len(b) - len(a) })
	for _, key := range keys {
		if key != "" {
			text = strings.ReplaceAll(text, key, "[redacted]")
		}
	}
	return text
}

type ModelCandidate struct {
	ID                   string
	Configured, Repeated bool
}

func (p Provider) configuredIDs() map[string]bool {
	configured := map[string]bool{}
	for alias, profile := range p.Models {
		configured[alias], configured[profile.ID] = true, true
	}
	return configured
}

// FetchModels keeps one row per upstream ID and separates existing mappings.
func (p Provider) FetchModels(ctx context.Context) ([]ModelCandidate, error) {
	client, err := provider.New(provider.WithBaseURL(p.BaseURL), provider.WithAPIKey(p.APIKey),
		provider.WithHeaders(resolveHeaders(p.HTTPHeaders, p.EnvHTTPHeaders)), provider.WithHTTPClient(p.requestClient("")))
	if err != nil {
		return nil, err
	}
	ids, err := client.ModelIDs(ctx)
	if err != nil {
		return nil, err
	}
	configured := p.configuredIDs()
	index := make(map[string]int)
	var candidates []ModelCandidate
	for _, id := range ids {
		if i, ok := index[id]; ok {
			candidates[i].Repeated = true
			continue
		}
		index[id] = len(candidates)
		candidates = append(candidates, ModelCandidate{ID: id, Configured: configured[id]})
	}
	return candidates, nil
}
