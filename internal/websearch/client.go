// Package websearch builds Cloud search providers from a selected tool channel.
package websearch

import (
	"errors"
	"strings"

	"clara/pkg/tool/web"
)

const (
	ProviderOpenSERP = "openserp"
	ProviderDeepSeek = "deepseek"
	MaxQueryRunes    = web.MaxWebQueryRunes
)

type Provider interface {
	web.Searcher
	web.Fetcher
}

func New(provider, endpoint, secret string) (Provider, error) {
	switch provider {
	case ProviderOpenSERP:
		return web.NewOpenSERP(web.OpenSERPConfig{BaseURL: endpoint})
	case ProviderDeepSeek:
		if strings.TrimSpace(secret) == "" {
			return nil, errors.New("DeepSeek search requires an API key")
		}
		endpoint = strings.TrimSuffix(strings.TrimRight(endpoint, "/"), "/v1")
		if endpoint == "" {
			endpoint = web.DeepSeekWebSearchBaseURL
		}
		return web.NewDeepSeek(web.DeepSeekConfig{
			BaseURL: endpoint, APIKey: secret, UserAgent: "Go-http-client/1.1",
		})
	default:
		return nil, errors.New("unsupported search provider")
	}
}
