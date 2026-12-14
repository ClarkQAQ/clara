// Package websearch builds Cloud search providers from a selected tool channel.
package websearch

import (
	"errors"
	"strings"

	"clara/pkg/tool"
)

const (
	ProviderOpenSERP = "openserp"
	ProviderDeepSeek = "deepseek"
	MaxQueryRunes    = tool.MaxWebQueryRunes
)

type Provider interface {
	tool.Searcher
	tool.Fetcher
}

func New(provider, endpoint, secret string) (Provider, error) {
	switch provider {
	case ProviderOpenSERP:
		return tool.NewOpenSERP(tool.OpenSERPConfig{BaseURL: endpoint})
	case ProviderDeepSeek:
		if strings.TrimSpace(secret) == "" {
			return nil, errors.New("DeepSeek search requires an API key")
		}
		endpoint = strings.TrimSuffix(strings.TrimRight(endpoint, "/"), "/v1")
		if endpoint == "" {
			endpoint = tool.DeepSeekWebSearchBaseURL
		}
		return tool.NewDeepSeek(tool.DeepSeekConfig{
			BaseURL: endpoint, APIKey: secret, ResponseLimit: 4 << 20, UserAgent: "Go-http-client/1.1",
		})
	default:
		return nil, errors.New("unsupported search provider")
	}
}
