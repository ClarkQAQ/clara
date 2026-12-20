package setting

import (
	"os"
	"strings"

	"clara/pkg/tool"
)

type WebSearch struct {
	QueryRunes   int    `toml:"query_runes"`
	Results      int    `toml:"results"`
	Provider     string `toml:"provider"`
	BaseURL      string `toml:"base_url"`
	APIKeyEnv    string `toml:"api_key_env"`
	FetchEnabled bool   `toml:"fetch_enabled"`
}

func (c WebSearch) apiKey() string {
	return strings.TrimSpace(os.Getenv(c.APIKeyEnv))
}

func (c Config) WebSearchProvider() (tool.Searcher, error) {
	config := c.Tools.WebSearch
	baseURL := strings.TrimSpace(config.BaseURL)
	switch strings.ToLower(strings.TrimSpace(config.Provider)) {
	case "":
		return nil, nil
	case "openserp":
		provider, err := tool.NewOpenSERP(tool.OpenSERPConfig{BaseURL: baseURL})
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
			baseURL = tool.DeepSeekWebSearchBaseURL
		}
		provider, err := tool.NewDeepSeek(tool.DeepSeekConfig{BaseURL: baseURL, APIKey: key})
		if err != nil {
			return nil, c.invalid("tools.web_search.base_url", err.Error())
		}
		return provider, nil
	default:
		return nil, c.invalid("tools.web_search.provider", "must be deepseek or openserp")
	}
}
