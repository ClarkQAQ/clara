package websearch

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func (c *Client) searchOpenSERP(ctx context.Context, query string, count int) (Results, error) {
	endpoint := c.baseURL.JoinPath("mega", "search")
	endpoint.RawQuery = url.Values{
		"text":     {query},
		"limit":    {strconv.Itoa(count)},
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
	if err := c.requestJSON(ctx, http.MethodGet, endpoint, "OpenSERP search", nil, &body); err != nil {
		return Results{}, err
	}
	if body.Results == nil {
		return Results{}, errors.New("the OpenSERP search response did not contain a results array")
	}
	results := Results{Items: make([]Result, 0, min(count, len(body.Results))), FailedEngines: body.Meta.EnginesFailed}
	for _, item := range body.Results {
		link := strings.TrimSpace(item.URL)
		if item.Type != "organic" || link == "" {
			continue
		}
		results.Items = append(results.Items, Result{
			Title:   strings.TrimSpace(item.Title),
			URL:     link,
			Summary: strings.TrimSpace(item.Snippet),
			Source:  strings.TrimSpace(item.Engine),
		})
		if len(results.Items) == count {
			break
		}
	}
	return results, nil
}

func (c *Client) fetchOpenSERP(ctx context.Context, rawURL string) (Page, error) {
	var body struct {
		Title    string `json:"title"`
		Markdown string `json:"markdown"`
	}
	err := c.requestJSON(ctx, http.MethodPost, c.baseURL.JoinPath("extract"), "OpenSERP fetch", fetchRequest{URL: rawURL}, &body)
	return Page{Title: body.Title, Markdown: body.Markdown}, err
}
