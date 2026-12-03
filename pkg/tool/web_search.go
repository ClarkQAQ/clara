package tool

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	webSearchDefaultCount = 10
	webSearchMaxCount     = 50
	// MaxWebQueryRunes is the maximum length of a trimmed web search query.
	MaxWebQueryRunes       = 128
	maxFetchedContentBytes = 128 << 10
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

// All returns web_search and web_fetch when supported.
func (s *Search) All() []Tool { return s.Tools(true) }

// Tools returns the tools enabled by the host and supported by the provider.
func (s *Search) Tools(fetchEnabled bool) []Tool {
	if s == nil || s.Provider == nil {
		return nil
	}
	fetcher, canFetch := s.Provider.(Fetcher)
	out := []Tool{s.searchTool(fetchEnabled && canFetch)}
	if fetchEnabled && canFetch {
		out = append(out, fetchTool(fetcher))
	}
	return out
}

func (s *Search) WebSearch() Tool {
	_, canFetch := s.Provider.(Fetcher)
	return s.searchTool(canFetch)
}

func (s *Search) searchTool(fetch bool) Tool {
	description := "Search the web and return ranked results with source links and summaries. Cite the source URLs that support your answer."
	if fetch {
		description += " Use web_fetch when you need the source page to verify a claim or read beyond the summary."
	}
	if _, ok := s.Provider.(*DeepSeek); ok {
		description += " DeepSeek supports site:example.com, -site:example.com, -keyword, \"exact phrase\", -\"exact phrase\", lang:zh,en, after:YYYY[-MM-DD], before:YYYY[-MM-DD], and OR between site: filters."
	}
	schema := fmt.Sprintf(`{
		"type": "object",
		"properties": {
			"query": {"type": "string", "description": "Question or keywords to search for, up to %d characters."},
			"count": {"type": "integer", "minimum": 1, "maximum": %d, "default": %d, "description": "Maximum number of results."}
		},
		"required": ["query"],
		"additionalProperties": false
	}`, MaxWebQueryRunes, webSearchMaxCount, webSearchDefaultCount)
	type input struct {
		Query string `json:"query"`
		Count int    `json:"count,omitempty"`
	}
	return Func(Definition{
		Name: "web_search", Description: description, InputSchema: []byte(schema),
		Effects: []Effect{EffectRead, EffectNetwork}, ParallelSafe: true,
	}, func(ctx context.Context, in input) (Result, error) {
		request, err := normalizeWebSearchRequest(Request(in))
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		response, err := s.Provider.Search(ctx, request)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		return TextResult(renderSearch(response)), nil
	})
}

func (s *Search) Fetch() Tool {
	fetcher, _ := s.Provider.(Fetcher)
	return fetchTool(fetcher)
}

func fetchTool(fetcher Fetcher) Tool {
	type input struct {
		URL string `json:"url" description:"Absolute HTTP or HTTPS URL of the page to read."`
	}
	return Func(Definition{
		Name: "web_fetch", Description: "Fetch one web page and return its title, source URL, and Markdown content. Cite the source URL when using the page.",
		Effects: []Effect{EffectRead, EffectNetwork}, ParallelSafe: true,
	}, func(ctx context.Context, in input) (Result, error) {
		if fetcher == nil {
			return ErrorResult("web fetch is unavailable"), nil
		}
		rawURL := strings.TrimSpace(in.URL)
		if _, err := parseWebURL(rawURL); err != nil {
			return ErrorResult(err.Error()), nil
		}
		page, err := fetcher.Fetch(ctx, rawURL)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		return TextResult(renderWebPage(page)), nil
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
	if len(content) > maxFetchedContentBytes {
		limit := maxFetchedContentBytes
		for !utf8.RuneStart(content[limit]) {
			limit--
		}
		content = content[:limit] + "\n\n[content truncated at 128 KiB]"
	}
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
