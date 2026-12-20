package tool

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// OpenSERPConfig configures OpenSERP search and page extraction.
type OpenSERPConfig struct {
	BaseURL    string
	HTTPClient HTTPDoer
}

// OpenSERP calls OpenSERP's search and extraction endpoints.
type OpenSERP struct {
	provider webProvider
}

// NewOpenSERP creates an OpenSERP provider.
func NewOpenSERP(config OpenSERPConfig) (*OpenSERP, error) {
	provider, err := newWebProvider(config.BaseURL, config.HTTPClient, 4<<20)
	if err != nil {
		return nil, fmt.Errorf("OpenSERP base URL: %w", err)
	}
	return &OpenSERP{provider: provider}, nil
}

func (o *OpenSERP) Search(ctx context.Context, request Request) (Response, error) {
	request, err := normalizeWebSearchRequest(ctx, request)
	if err != nil {
		return Response{}, err
	}
	endpoint := o.provider.baseURL.JoinPath("mega", "search")
	endpoint.RawQuery = url.Values{
		"text":     {request.Query},
		"limit":    {strconv.Itoa(request.Count)},
		"format":   {"json"},
		"features": {"false"},
	}.Encode()
	var body struct {
		Results []struct {
			Type    string `json:"type"`
			Title   string `json:"title"`
			URL     string `json:"url"`
			Snippet string `json:"snippet"`
			Engine  string `json:"engine"`
		} `json:"results"`
		Meta struct {
			EnginesFailed []string `json:"engines_failed"`
		} `json:"meta"`
	}
	if err := o.provider.requestJSON(ctx, http.MethodGet, endpoint, "OpenSERP search", nil, &body); err != nil {
		return Response{}, err
	}
	if body.Results == nil {
		return Response{}, errors.New("the OpenSERP search response did not contain a results array")
	}
	results := Response{
		Results:       make([]SearchResult, 0, min(request.Count, len(body.Results))),
		FailedEngines: body.Meta.EnginesFailed,
	}
	for _, item := range body.Results {
		link := strings.TrimSpace(item.URL)
		if item.Type != "organic" || link == "" {
			continue
		}
		results.Results = append(results.Results, SearchResult{
			Title:    strings.TrimSpace(item.Title),
			URL:      link,
			Summary:  strings.TrimSpace(item.Snippet),
			SiteName: strings.TrimSpace(item.Engine),
		})
		if len(results.Results) == request.Count {
			break
		}
	}
	return results, nil
}

func (o *OpenSERP) Fetch(ctx context.Context, rawURL string) (Page, error) {
	var body struct {
		Title    string `json:"title"`
		Markdown string `json:"markdown"`
	}
	target, err := o.provider.fetch(ctx, o.provider.baseURL.JoinPath("extract"), "OpenSERP fetch", rawURL, &body)
	if err != nil {
		return Page{}, err
	}
	return fetchedPage(target, body.Title, body.Markdown)
}
