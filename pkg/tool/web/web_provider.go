package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"clara/pkg/core"
	"clara/pkg/util/httputil"
)

// HTTPDoer is the web provider's HTTP client contract.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

type webProvider struct {
	baseURL       *url.URL
	apiKey        string
	http          HTTPDoer
	userAgent     string
	responseLimit int
	retry         bool
}

func newWebProvider(baseURL string, httpClient HTTPDoer, responseLimit int) (webProvider, error) {
	base, err := parseWebURL(strings.TrimSpace(baseURL))
	if err != nil {
		return webProvider{}, err
	}
	if base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
		return webProvider{}, errors.New("base URL must not include a query or fragment")
	}
	if httpClient == nil {
		httpClient = httputil.Client(0)
	}
	return webProvider{baseURL: base, http: httpClient, responseLimit: responseLimit}, nil
}

func normalizeWebSearchRequest(ctx context.Context, request Request) (Request, error) {
	limits := core.ToolLimitsFrom(ctx)
	request.Query = strings.TrimSpace(request.Query)
	if request.Query == "" {
		return Request{}, errors.New("the search query cannot be empty")
	}
	if utf8.RuneCountInString(request.Query) > limits.WebQueryRunes {
		return Request{}, fmt.Errorf("the search query cannot exceed %d characters", limits.WebQueryRunes)
	}
	if request.Count <= 0 {
		request.Count = min(webSearchDefaultCount, limits.WebResults)
	}
	if request.Count > limits.WebResults {
		return Request{}, fmt.Errorf("search count cannot exceed %d", limits.WebResults)
	}
	return request, nil
}

func parseWebURL(rawURL string) (*url.URL, error) {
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

func (p webProvider) fetch(ctx context.Context, endpoint *url.URL, operation, rawURL string, output any) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if _, err := parseWebURL(rawURL); err != nil {
		return "", err
	}
	return rawURL, p.requestJSON(ctx, http.MethodPost, endpoint, operation, map[string]string{"url": rawURL}, output)
}

func fetchedPage(rawURL, title, content string) (Page, error) {
	if content = strings.TrimSpace(content); content == "" {
		return Page{}, errors.New("the fetched page contained no Markdown content")
	}
	return Page{Title: strings.TrimSpace(title), URL: rawURL, Content: content}, nil
}

func (p webProvider) requestJSON(ctx context.Context, method string, endpoint *url.URL, operation string, input, output any) error {
	var body []byte
	if input != nil {
		var err error
		body, err = json.Marshal(input)
		if err != nil {
			return fmt.Errorf("encode %s request: %w", operation, err)
		}
	}
	for attempt := 0; ; attempt++ {
		status, retryAfter, err := p.requestOnce(ctx, method, endpoint.String(), operation, body, output)
		if err == nil || attempt > 0 || !p.retry || !webRetryableStatus(status) {
			return err
		}
		timer := time.NewTimer(webRetryWait(retryAfter))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (p webProvider) requestOnce(ctx context.Context, method, endpoint, operation string, body []byte, output any) (int, string, error) {
	request, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, "", fmt.Errorf("build %s request: %s", operation, p.redact(err.Error()))
	}
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if p.apiKey != "" {
		request.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	if p.userAgent != "" {
		request.Header.Set("User-Agent", p.userAgent)
	}
	response, err := p.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return 0, "", ctx.Err()
		}
		return 0, "", fmt.Errorf("send %s request: %s", operation, p.redact(err.Error()))
	}
	defer response.Body.Close()
	var stream io.Reader = response.Body
	if p.responseLimit > 0 && int64(p.responseLimit) < math.MaxInt64 {
		stream = io.LimitReader(stream, int64(p.responseLimit)+1)
	}
	payload, err := io.ReadAll(stream)
	if err != nil {
		if ctx.Err() != nil {
			return 0, "", ctx.Err()
		}
		return 0, "", fmt.Errorf("read %s response: %s", operation, p.redact(err.Error()))
	}
	if p.responseLimit > 0 && len(payload) > p.responseLimit {
		limit := fmt.Sprintf("%d bytes", p.responseLimit)
		if p.responseLimit%(1<<20) == 0 {
			limit = fmt.Sprintf("%d MiB", p.responseLimit>>20)
		}
		return 0, "", fmt.Errorf("the %s response exceeded %s", operation, limit)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message := p.redact(webResponseMessage(response.StatusCode, payload))
		return response.StatusCode, response.Header.Get("Retry-After"), fmt.Errorf("%s returned HTTP %d: %s", operation, response.StatusCode, message)
	}
	if err := json.Unmarshal(payload, output); err != nil {
		return 0, "", fmt.Errorf("the %s response was not valid JSON", operation)
	}
	return response.StatusCode, "", nil
}

func (p webProvider) redact(message string) string {
	if p.apiKey == "" {
		return message
	}
	return strings.ReplaceAll(message, p.apiKey, "[redacted]")
}

func webResponseMessage(status int, body []byte) string {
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

func webRetryableStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || (status >= 500 && status < 600)
}

func webRetryWait(value string) time.Duration {
	const maxRetryWait = 5 * time.Second
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		return time.Duration(min(seconds, uint64(maxRetryWait/time.Second))) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return min(max(time.Until(at), 0), maxRetryWait)
	}
	return 200 * time.Millisecond
}
