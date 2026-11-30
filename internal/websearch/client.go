// Package websearch connects the Agent's web tools to a configured HTTP provider.
package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ProviderOpenSERP = "openserp"
	ProviderDeepSeek = "deepseek"
	DefaultCount     = 10
	MaxCount         = 50
	MaxQueryRunes    = 128

	requestTimeout   = 60 * time.Second
	maxResponseBytes = 4 << 20
	defaultRetryWait = 200 * time.Millisecond
	maxRetryWait     = 5 * time.Second
)

type Config struct {
	Provider        string
	OpenSERPBaseURL string
	DeepSeekBaseURL string
	DeepSeekAPIKey  string
}

type Result struct {
	Title     string
	URL       string
	Summary   string
	Source    string
	Date      string
	Score     *float64
	Authority *int
}

type Results struct {
	Items         []Result
	FailedEngines []string
}

type Page struct {
	Title    string
	URL      string
	Markdown string
}

type fetchRequest struct {
	URL string `json:"url"`
}

type Client struct {
	provider string
	baseURL  *url.URL
	apiKey   string
	http     *http.Client
}

func New(config Config) (*Client, error) {
	client := &Client{
		provider: strings.ToLower(strings.TrimSpace(config.Provider)),
		http:     &http.Client{Timeout: requestTimeout},
	}
	var baseURL, baseURLName string
	switch client.provider {
	case "":
		return nil, nil
	case ProviderOpenSERP:
		baseURL, baseURLName = strings.TrimSpace(config.OpenSERPBaseURL), "WEB_SEARCH_OPENSERP_BASE_URL"
	case ProviderDeepSeek:
		baseURL, baseURLName = strings.TrimSpace(config.DeepSeekBaseURL), "WEB_SEARCH_DEEPSEEK_API_BASE_URL"
		if baseURL == "" {
			baseURL = "https://api.deepseek.com"
		}
		client.apiKey = strings.TrimSpace(config.DeepSeekAPIKey)
		if client.apiKey == "" {
			return nil, errors.New("WEB_SEARCH_DEEPSEEK_API_KEY is required when WEB_SEARCH_PROVIDER is deepseek")
		}
	default:
		return nil, errors.New("WEB_SEARCH_PROVIDER must be openserp or deepseek when set")
	}
	parsed, err := parseHTTPURL(baseURL)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", baseURLName, err)
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return nil, fmt.Errorf("%s must be a base URL without a query or fragment", baseURLName)
	}
	client.baseURL = parsed
	return client, nil
}

func (c *Client) Provider() string {
	return c.provider
}

func (c *Client) Search(ctx context.Context, query string, count int) (Results, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return Results{}, errors.New("the search query cannot be empty")
	}
	if utf8.RuneCountInString(query) > MaxQueryRunes {
		return Results{}, fmt.Errorf("the search query cannot exceed %d characters", MaxQueryRunes)
	}
	if count < 1 || count > MaxCount {
		return Results{}, fmt.Errorf("the search result count must be between 1 and %d", MaxCount)
	}
	if c.provider == ProviderOpenSERP {
		return c.searchOpenSERP(ctx, query, count)
	}
	return c.searchDeepSeek(ctx, query, count)
}

func (c *Client) Fetch(ctx context.Context, rawURL string) (Page, error) {
	rawURL = strings.TrimSpace(rawURL)
	if _, err := parseHTTPURL(rawURL); err != nil {
		return Page{}, err
	}
	var page Page
	var err error
	if c.provider == ProviderOpenSERP {
		page, err = c.fetchOpenSERP(ctx, rawURL)
	} else {
		page, err = c.fetchDeepSeek(ctx, rawURL)
	}
	if err != nil {
		return Page{}, err
	}
	page.Title = strings.TrimSpace(page.Title)
	page.Markdown = strings.TrimSpace(page.Markdown)
	if page.Markdown == "" {
		return Page{}, errors.New("the fetched page contained no Markdown content")
	}
	page.URL = rawURL
	return page, nil
}

func parseHTTPURL(rawURL string) (*url.URL, error) {
	if len(rawURL) > 8192 {
		return nil, errors.New("the URL cannot exceed 8192 bytes")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return nil, errors.New("an HTTP or HTTPS URL with a host is required")
	}
	if parsed.User != nil {
		return nil, errors.New("the URL cannot include a username or password")
	}
	return parsed, nil
}

func (c *Client) requestJSON(ctx context.Context, method string, endpoint *url.URL, operation string, input, output any) error {
	var body []byte
	if input != nil {
		var err error
		body, err = json.Marshal(input)
		if err != nil {
			return fmt.Errorf("encode %s request: %w", operation, err)
		}
	}
	for attempt := 0; ; attempt++ {
		status, retryAfter, err := c.requestOnce(ctx, method, endpoint.String(), operation, body, output)
		if err == nil || attempt > 0 || c.provider != ProviderDeepSeek || !retryableStatus(status) {
			return err
		}
		timer := time.NewTimer(retryWait(retryAfter))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (c *Client) requestOnce(ctx context.Context, method, endpoint, operation string, body []byte, output any) (int, string, error) {
	request, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, "", fmt.Errorf("build %s request: %s", operation, c.redact(err.Error()))
	}
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if c.apiKey != "" {
		request.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return 0, "", ctx.Err()
		}
		return 0, "", fmt.Errorf("send %s request: %s", operation, c.redact(err.Error()))
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return 0, "", ctx.Err()
		}
		return 0, "", fmt.Errorf("read %s response: %s", operation, c.redact(err.Error()))
	}
	if len(payload) > maxResponseBytes {
		return 0, "", fmt.Errorf("the %s response exceeded 4 MiB", operation)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message := c.redact(responseMessage(response.StatusCode, payload))
		return response.StatusCode, response.Header.Get("Retry-After"), fmt.Errorf("%s returned HTTP %d: %s", operation, response.StatusCode, message)
	}
	if err := json.Unmarshal(payload, output); err != nil {
		return 0, "", fmt.Errorf("the %s response was not valid JSON", operation)
	}
	return response.StatusCode, "", nil
}

func (c *Client) redact(message string) string {
	if c.apiKey == "" {
		return message
	}
	return strings.ReplaceAll(message, c.apiKey, "[redacted]")
}

func responseMessage(status int, body []byte) string {
	var envelope struct {
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &envelope) == nil {
		if message := strings.TrimSpace(envelope.Message); message != "" {
			return message
		}
		var detail struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(envelope.Error, &detail) == nil {
			if message := strings.TrimSpace(detail.Message); message != "" {
				return message
			}
		}
		var code string
		if json.Unmarshal(envelope.Error, &code) == nil && code != "" {
			return code
		}
	}
	return http.StatusText(status)
}

func retryableStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || (status >= 500 && status < 600)
}

func retryWait(value string) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		return time.Duration(min(seconds, uint64(maxRetryWait/time.Second))) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return min(max(time.Until(at), 0), maxRetryWait)
	}
	return defaultRetryWait
}
