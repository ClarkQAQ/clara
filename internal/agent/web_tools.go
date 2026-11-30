package agent

import (
	"context"
	"fmt"
	"strings"

	"clara-cloud/internal/websearch"
	"clara-code/pkg/tool"
)

const maxFetchedContentBytes = 128 << 10

const webSearchInputSchema = `{
  "type": "object",
  "properties": {
    "query": {"type": "string", "description": "Question or keywords to search for, up to 128 characters."},
    "count": {"type": "integer", "minimum": 1, "maximum": 50, "default": 10, "description": "Maximum number of results."}
  },
  "required": ["query"],
  "additionalProperties": false
}`

func (s *Service) webTools() []tool.Tool {
	if s.WebSearch == nil {
		return nil
	}
	client := s.WebSearch
	description := "Search the web and return ranked results with source links and summaries. Cite the source URLs that support your answer."
	if s.WebFetchEnabled {
		description += " Use web_fetch when you need the source page to verify a claim or read beyond the summary."
	}
	if client.Provider() == websearch.ProviderDeepSeek {
		description += ` DeepSeek supports site:example.com, -site:example.com, -keyword, "exact phrase", -"exact phrase", lang:zh,en, after:YYYY[-MM-DD], before:YYYY[-MM-DD], and OR between site: filters.`
	}
	search := tool.Func(tool.Definition{
		Name: "web_search", Description: description, InputSchema: []byte(webSearchInputSchema),
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in struct {
		Query string `json:"query"`
		Count int    `json:"count,omitempty"`
	}) (tool.Result, error) {
		if in.Count == 0 {
			in.Count = websearch.DefaultCount
		}
		results, err := client.Search(ctx, in.Query, in.Count)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return tool.TextResult(renderWebSearch(results)), nil
	})
	if !s.WebFetchEnabled {
		return []tool.Tool{search}
	}
	fetch := tool.Func(tool.Definition{
		Name: "web_fetch", Description: "Fetch one web page and return its title, source URL, and Markdown content. Cite the source URL when using the page.",
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in struct {
		URL string `json:"url" description:"Absolute HTTP or HTTPS URL of the page to read."`
	}) (tool.Result, error) {
		page, err := client.Fetch(ctx, in.URL)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return tool.TextResult(renderWebPage(page)), nil
	})
	return []tool.Tool{search, fetch}
}

func renderWebSearch(results websearch.Results) string {
	var out strings.Builder
	if len(results.Items) == 0 {
		out.WriteString("No web results were found.\n")
	}
	for i, item := range results.Items {
		title := item.Title
		if title == "" {
			title = "Untitled result"
		}
		fmt.Fprintf(&out, "%d. %s\n%s\n", i+1, title, item.URL)
		if item.Summary != "" {
			fmt.Fprintln(&out, item.Summary)
		}
		var metadata []string
		if item.Source != "" {
			metadata = append(metadata, item.Source)
		}
		if item.Date != "" {
			metadata = append(metadata, item.Date)
		}
		if item.Score != nil {
			metadata = append(metadata, fmt.Sprintf("rank score %.2f", *item.Score))
		}
		if item.Authority != nil && *item.Authority >= 0 {
			metadata = append(metadata, fmt.Sprintf("authority %d/4", *item.Authority))
		}
		if len(metadata) > 0 {
			fmt.Fprintln(&out, strings.Join(metadata, " · "))
		}
		out.WriteByte('\n')
	}
	if len(results.FailedEngines) > 0 {
		fmt.Fprintln(&out, "Search engines that failed:", strings.Join(results.FailedEngines, ", "))
	}
	return strings.TrimSpace(out.String())
}

func renderWebPage(page websearch.Page) string {
	heading := page.URL
	if page.Title != "" && page.Title != page.URL {
		heading = page.Title + "\n" + page.URL
	}
	content, clipped := clipActivity(page.Markdown, maxFetchedContentBytes)
	if clipped {
		content += "\n\n[content truncated at 128 KiB]"
	}
	return heading + "\n\n" + content
}
