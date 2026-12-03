// Package websearch configures the shared web tools from Cloud environment settings.
package websearch

import (
	"errors"
	"fmt"
	"strings"

	"clara/pkg/tool"
)

const (
	ProviderOpenSERP = "openserp"
	ProviderDeepSeek = "deepseek"
	MaxQueryRunes    = tool.MaxWebQueryRunes
)

type Config struct {
	Provider        string
	OpenSERPBaseURL string
	DeepSeekBaseURL string
	DeepSeekAPIKey  string
}

type Client struct {
	*tool.Search
}

func New(config Config) (*Client, error) {
	switch strings.ToLower(strings.TrimSpace(config.Provider)) {
	case "":
		return nil, nil
	case ProviderOpenSERP:
		provider, err := tool.NewOpenSERP(tool.OpenSERPConfig{BaseURL: config.OpenSERPBaseURL})
		if err != nil {
			return nil, fmt.Errorf("WEB_SEARCH_OPENSERP_BASE_URL: %w", err)
		}
		return &Client{Search: tool.NewSearch(provider)}, nil
	case ProviderDeepSeek:
		key := strings.TrimSpace(config.DeepSeekAPIKey)
		if key == "" {
			return nil, errors.New("WEB_SEARCH_DEEPSEEK_API_KEY is required when WEB_SEARCH_PROVIDER is deepseek")
		}
		baseURL := strings.TrimSpace(config.DeepSeekBaseURL)
		if baseURL == "" {
			baseURL = tool.DeepSeekWebSearchBaseURL
		}
		provider, err := tool.NewDeepSeek(tool.DeepSeekConfig{
			BaseURL: baseURL, APIKey: key, ResponseLimit: 4 << 20, UserAgent: "Go-http-client/1.1",
		})
		if err != nil {
			return nil, fmt.Errorf("WEB_SEARCH_DEEPSEEK_API_BASE_URL: %w", err)
		}
		return &Client{Search: tool.NewSearch(provider)}, nil
	default:
		return nil, errors.New("WEB_SEARCH_PROVIDER must be openserp or deepseek when set")
	}
}
