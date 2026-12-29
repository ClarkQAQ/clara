package setting

import (
	"os"
	"strings"

	"clara/pkg/tool/web"
)

type WebSearch struct {
	RequestTimeoutSeconds int    `json:"request_timeout_seconds"`
	Enabled               *bool  `json:"enabled"`
	QueryRunes            int    `json:"query_runes"`
	Results               int    `json:"results"`
	Provider              string `json:"provider"`
	BaseURL               string `json:"base_url"`
	APIKeyEnv             string `json:"api_key_env"`
	FetchEnabled          *bool  `json:"fetch_enabled,omitempty"`
}

func (c WebSearch) Configured() bool {
	return c.RequestTimeoutSeconds != 0 || c.Enabled != nil || c.Provider != "" || c.BaseURL != "" || c.APIKeyEnv != "" || c.FetchEnabled != nil && *c.FetchEnabled
}

func (c WebSearch) apiKey() string {
	return strings.TrimSpace(os.Getenv(c.APIKeyEnv))
}

func (c Config) WebSearchProvider() (web.Searcher, error) {
	config := c.Tools.WebSearch
	if !Enabled(config.Enabled) {
		return nil, nil
	}
	baseURL := strings.TrimSpace(config.BaseURL)
	switch strings.ToLower(strings.TrimSpace(config.Provider)) {
	case "":
		if config.Configured() {
			return nil, c.invalid("tools.web_search.provider", "must be deepseek or openserp")
		}
		return nil, nil
	case "openserp":
		provider, err := web.NewOpenSERP(web.OpenSERPConfig{BaseURL: baseURL})
		if err != nil {
			return nil, c.invalid("tools.web_search.base_url", err.Error())
		}
		return provider, nil
	case "deepseek":
		key := config.apiKey()
		if key == "" {
			return nil, c.invalid("tools.web_search.api_key_env", "must name an environment variable containing a DeepSeek API key")
		}
		if baseURL == "" {
			baseURL = web.DeepSeekWebSearchBaseURL
		}
		provider, err := web.NewDeepSeek(web.DeepSeekConfig{BaseURL: baseURL, APIKey: key})
		if err != nil {
			return nil, c.invalid("tools.web_search.base_url", err.Error())
		}
		return provider, nil
	default:
		return nil, c.invalid("tools.web_search.provider", "must be deepseek or openserp")
	}
}
