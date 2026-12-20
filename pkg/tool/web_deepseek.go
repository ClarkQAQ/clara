package tool

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// DeepSeekWebSearchBaseURL is the hosted DeepSeek API endpoint.
const DeepSeekWebSearchBaseURL = "https://api.deepseek.com"

// DeepSeekConfig configures the DeepSeek search and fetch API.
type DeepSeekConfig struct {
	BaseURL       string
	APIKey        string
	HTTPClient    HTTPDoer
	UserAgent     string
	ResponseLimit int // Response size in bytes, up to 8 MiB. Zero uses 8 MiB.
}

// DeepSeek calls DeepSeek's search and fetch endpoints.
type DeepSeek struct {
	provider webProvider
}

// NewDeepSeek creates a DeepSeek provider.
func NewDeepSeek(config DeepSeekConfig) (*DeepSeek, error) {
	const maxResponseLimit = 8 << 20
	limit := config.ResponseLimit
	if limit <= 0 || limit > maxResponseLimit {
		limit = maxResponseLimit
	}
	provider, err := newWebProvider(config.BaseURL, config.HTTPClient, limit)
	if err != nil {
		return nil, fmt.Errorf("DeepSeek base URL: %w", err)
	}
	provider.apiKey = strings.TrimSpace(config.APIKey)
	provider.userAgent = first(config.UserAgent, "clara-core/dev")
	provider.retry = true
	return &DeepSeek{provider: provider}, nil
}

const DeepSeekSearchSyntax = "DeepSeek supports site:example.com, -site:example.com, -keyword, \"exact phrase\", -\"exact phrase\", lang:zh,en, after:YYYY[-MM-DD], before:YYYY[-MM-DD], and OR between site: filters."

func (*DeepSeek) SearchSyntax() string { return DeepSeekSearchSyntax }

func (d *DeepSeek) Search(ctx context.Context, request Request) (Response, error) {
	if d.provider.apiKey == "" {
		return Response{}, errors.New("search: API key is not configured")
	}
	request, err := normalizeWebSearchRequest(ctx, request)
	if err != nil {
		return Response{}, err
	}
	var payload struct {
		Results []struct {
			Title       string   `json:"title"`
			URL         string   `json:"url"`
			Snippet     string   `json:"snippet"`
			Summary     string   `json:"summary"`
			Content     string   `json:"content"`
			SiteName    string   `json:"site_name"`
			Date        string   `json:"date"`
			RerankScore *float64 `json:"rerank_score"`
			Authority   *int     `json:"authority"`
		} `json:"results"`
	}
	endpoint := d.provider.baseURL.JoinPath("v1", "tools", "search")
	input := struct {
		Query       string `json:"query"`
		Count       int    `json:"count"`
		NeedContent bool   `json:"need_content"`
	}{Query: request.Query, Count: request.Count}
	if err := d.provider.requestJSON(ctx, http.MethodPost, endpoint, "DeepSeek search", input, &payload); err != nil {
		return Response{}, err
	}
	if payload.Results == nil {
		return Response{}, errors.New("the DeepSeek search response did not contain a results array")
	}
	response := Response{Results: make([]SearchResult, 0, min(request.Count, len(payload.Results)))}
	for _, item := range payload.Results {
		link := strings.TrimSpace(item.URL)
		if link == "" {
			continue
		}
		result := SearchResult{
			Title: strings.TrimSpace(item.Title), URL: link,
			Summary: first(item.Summary, item.Snippet), Content: item.Content,
			SiteName: strings.TrimSpace(item.SiteName), Date: strings.TrimSpace(item.Date), Authority: item.Authority,
		}
		if item.RerankScore != nil {
			result.Score, result.ScoreReported = *item.RerankScore, true
		}
		response.Results = append(response.Results, result)
		if len(response.Results) == request.Count {
			break
		}
	}
	return response, nil
}

func (d *DeepSeek) Fetch(ctx context.Context, rawURL string) (Page, error) {
	if d.provider.apiKey == "" {
		return Page{}, errors.New("search: API key is not configured")
	}
	var body struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	endpoint := d.provider.baseURL.JoinPath("v1", "tools", "fetch")
	target, err := d.provider.fetch(ctx, endpoint, "DeepSeek fetch", rawURL, &body)
	if err != nil {
		return Page{}, err
	}
	return fetchedPage(target, body.Title, body.Content)
}
