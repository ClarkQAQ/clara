// Package web provides search and fetch tools backed by host-selected providers.
package web

import (
	"context"
	"fmt"
	"strings"

	"clara/pkg/core"
	"clara/pkg/tool"
)

const (
	webSearchDefaultCount = 10
	// MaxWebQueryRunes is the default query length when no override is set.
	MaxWebQueryRunes = core.DefaultWebQueryRunes
)

// Request is one provider-independent search.
type Request struct {
	Query string
	Count int
}

// SearchResult is one search result.
type SearchResult struct {
	Title         string
	URL           string
	Summary       string
	Content       string
	SiteName      string
	Date          string
	Score         float64
	ScoreReported bool
	Authority     *int
}

// Response is one search answer.
type Response struct {
	Answer        string
	Results       []SearchResult
	FailedEngines []string
}

// Page is one fetched web page.
type Page struct {
	Title   string
	URL     string
	Content string
}

// Searcher performs web searches.
type Searcher interface {
	Search(context.Context, Request) (Response, error)
}

// Fetcher fetches a single page.
type Fetcher interface {
	Fetch(context.Context, string) (Page, error)
}

// Search groups search tools over one provider.
type Search struct {
	Provider Searcher
}

// NewSearch creates a search tool set.
func NewSearch(provider Searcher) *Search { return &Search{Provider: provider} }

// All returns clara__web__search and clara__web__fetch when supported.
func (s *Search) All() []tool.Tool { return s.Tools(true) }

// Tools returns the tools enabled by the host and supported by the provider.
func (s *Search) Tools(fetchEnabled bool) []tool.Tool {
	if s == nil || s.Provider == nil {
		return nil
	}
	fetcher, canFetch := s.Provider.(Fetcher)
	out := []tool.Tool{s.searchTool(fetchEnabled && canFetch)}
	if fetchEnabled && canFetch {
		out = append(out, fetchTool(fetcher))
	}
	return out
}

func (s *Search) WebSearch() tool.Tool {
	_, canFetch := s.Provider.(Fetcher)
	return s.searchTool(canFetch)
}

func (s *Search) searchTool(fetch bool) tool.Tool {
	description := "Search the web and return ranked results as text with source links and summaries. Cite the source URLs that support your answer."
	if fetch {
		description += " Use clara__web__fetch when you need the source page to verify a claim or read beyond the summary."
	}
	if provider, ok := s.Provider.(interface{ SearchSyntax() string }); ok {
		if syntax := provider.SearchSyntax(); syntax != "" {
			description += " " + syntax
		}
	}
	schema := fmt.Sprintf(`{
		"type": "object",
		"properties": {
			"query": {"type": "string", "minLength": 1, "description": "Question or keywords to search for."},
			"count": {"type": "integer", "minimum": 1, "description": "Maximum number of results. Omit to request up to %d within the provider's limit."}
		},
		"required": ["query"],
		"additionalProperties": false
	}`, webSearchDefaultCount)
	type input struct {
		Query string `json:"query"`
		Count int    `json:"count,omitempty"`
	}
	return tool.Func(tool.Definition{
		Name: "clara__web__search", Description: description, InputSchema: []byte(schema),
		OutputSchema: tool.TextSchema(),
		Effects:      []tool.Effect{tool.EffectRead, tool.EffectNetwork}, ParallelSafe: true,
	}, func(ctx context.Context, in input) (tool.Result, error) {
		request, err := normalizeWebSearchRequest(ctx, Request(in))
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		response, err := s.Provider.Search(ctx, request)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return tool.TextResult(renderSearch(response)), nil
	})
}

func (s *Search) Fetch() tool.Tool {
	fetcher, _ := s.Provider.(Fetcher)
	return fetchTool(fetcher)
}

func fetchTool(fetcher Fetcher) tool.Tool {
	type input struct {
		URL string `json:"url" minLength:"1" description:"Absolute HTTP or HTTPS URL without credentials, up to 8192 bytes."`
	}
	return tool.Func(tool.Definition{
		Name: "clara__web__fetch", Description: "Fetch one web page and return its title, source URL, and Markdown content. Cite the source URL when using the page.",
		OutputSchema: tool.TextSchema(),
		Effects:      []tool.Effect{tool.EffectRead, tool.EffectNetwork}, ParallelSafe: true,
	}, func(ctx context.Context, in input) (tool.Result, error) {
		if fetcher == nil {
			return tool.ErrorResult("web fetch is unavailable"), nil
		}
		rawURL := strings.TrimSpace(in.URL)
		if _, err := parseWebURL(rawURL); err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		page, err := fetcher.Fetch(ctx, rawURL)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return tool.TextResult(renderWebPage(page)), nil
	})
}

func renderSearch(response Response) string {
	var out strings.Builder
	if response.Answer != "" {
		out.WriteString(response.Answer)
		out.WriteString("\n\n")
	}
	if len(response.Results) == 0 && response.Answer == "" {
		out.WriteString("No web results were found.\n")
	}
	for i, item := range response.Results {
		fmt.Fprintf(&out, "%d. %s\n", i+1, first(item.Title, "Untitled result"))
		if item.URL != "" {
			fmt.Fprintln(&out, item.URL)
		}
		if summary := first(item.Summary, item.Content); summary != "" {
			fmt.Fprintln(&out, summary)
		}
		var metadata []string
		for _, field := range []string{item.SiteName, item.Date} {
			if field != "" {
				metadata = append(metadata, field)
			}
		}
		if item.ScoreReported || item.Score != 0 {
			metadata = append(metadata, fmt.Sprintf("rank score %.2f", item.Score))
		}
		if item.Authority != nil && *item.Authority >= 0 {
			metadata = append(metadata, fmt.Sprintf("authority %d/4", *item.Authority))
		}
		if len(metadata) > 0 {
			fmt.Fprintln(&out, strings.Join(metadata, " · "))
		}
		out.WriteByte('\n')
	}
	if len(response.FailedEngines) > 0 {
		fmt.Fprintln(&out, "Search engines that failed:", strings.Join(response.FailedEngines, ", "))
	}
	return strings.TrimSpace(out.String())
}

func renderWebPage(page Page) string {
	heading := page.URL
	if page.Title != "" && page.Title != page.URL {
		heading = page.Title + "\n" + page.URL
	}
	content := strings.ToValidUTF8(page.Content, "�")
	return heading + "\n\n" + content
}

func first(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}
