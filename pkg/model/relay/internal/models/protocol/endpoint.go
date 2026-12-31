package protocol

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"clara/pkg/util/httputil"
)

const defaultUserAgent = "clara-core/dev"

// HTTPDoer is the HTTP client contract used by the adapter.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// Config configures a model endpoint.
type Config struct {
	BaseURL       string
	APIKey        string
	Model         string
	Provider      string
	Headers       http.Header
	HTTPClient    HTTPDoer
	UserAgent     string
	ContextWindow int
	MaxOutput     int
	MaxRetries    int
}

func (config *Config) Prepare(protocol string) error {
	config.BaseURL = strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	if config.BaseURL == "" {
		return errors.New(protocol + ": base URL is required")
	}
	parsed, err := url.Parse(config.BaseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("%s: invalid base URL %q", protocol, config.BaseURL)
	}
	if strings.TrimSpace(config.Model) == "" {
		return errors.New(protocol + ": model is required")
	}
	config.Headers = config.Headers.Clone()
	if config.HTTPClient == nil {
		config.HTTPClient = httputil.Client(0)
	}
	config.UserAgent = cmp.Or(config.UserAgent, defaultUserAgent)
	config.Provider = cmp.Or(config.Provider, protocol)
	return nil
}

func (config Config) Post(ctx context.Context, path string, body []byte) (*http.Response, error) {
	endpoint := config.BaseURL + path
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "text/event-stream")
	request.Header.Set("User-Agent", config.UserAgent)
	for key, values := range config.Headers {
		request.Header[key] = append([]string(nil), values...)
	}
	if config.APIKey != "" {
		request.Header.Set("Authorization", "Bearer "+config.APIKey)
	}
	return config.HTTPClient.Do(request)
}
