package websearch

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

func (c *Client) searchDeepSeek(ctx context.Context, query string, count int) (Results, error) {
	input := struct {
		Query       string `json:"query"`
		Count       int    `json:"count"`
		NeedContent bool   `json:"need_content"`
	}{Query: query, Count: count, NeedContent: false}
	var body struct {
		Results []struct {
			Score     *float64 `json:"rerank_score"`
			Title     string   `json:"title"`
			URL       string   `json:"url"`
			Snippet   string   `json:"snippet"`
			Summary   string   `json:"summary"`
			SiteName  string   `json:"site_name"`
			Date      string   `json:"date"`
			Authority *int     `json:"authority"`
		} `json:"results"`
	}
	if err := c.requestJSON(ctx, http.MethodPost, c.baseURL.JoinPath("v1", "tools", "search"), "DeepSeek search", input, &body); err != nil {
		return Results{}, err
	}
	if body.Results == nil {
		return Results{}, errors.New("the DeepSeek search response did not contain a results array")
	}
	results := Results{Items: make([]Result, 0, min(count, len(body.Results)))}
	for _, item := range body.Results {
		link := strings.TrimSpace(item.URL)
		if link == "" {
			continue
		}
		summary := strings.TrimSpace(item.Summary)
		if summary == "" {
			summary = strings.TrimSpace(item.Snippet)
		}
		results.Items = append(results.Items, Result{
			Title:     strings.TrimSpace(item.Title),
			URL:       link,
			Summary:   summary,
			Source:    strings.TrimSpace(item.SiteName),
			Date:      strings.TrimSpace(item.Date),
			Score:     item.Score,
			Authority: item.Authority,
		})
		if len(results.Items) == count {
			break
		}
	}
	return results, nil
}

func (c *Client) fetchDeepSeek(ctx context.Context, rawURL string) (Page, error) {
	var body struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	err := c.requestJSON(ctx, http.MethodPost, c.baseURL.JoinPath("v1", "tools", "fetch"), "DeepSeek fetch", fetchRequest{URL: rawURL}, &body)
	return Page{Title: body.Title, Markdown: body.Content}, err
}
