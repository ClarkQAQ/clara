package tool

import (
	"context"
	"fmt"
	"strings"

	clarafs "clara/pkg/tool/fs"
)

func (s *Files) Grep() Tool {
	type input struct {
		Offset         int      `json:"offset,omitempty" minimum:"0" description:"Number of previous results to skip."`
		Path           string   `json:"path,omitempty" description:"search root; defaults to the active working directory"`
		Query          string   `json:"query" minLength:"1" description:"Literal text, whitespace is significant."`
		MatchCase      bool     `json:"match_case,omitempty" description:"case-sensitive search; default false"`
		Limit          int      `json:"limit,omitempty" minimum:"0" description:"Matching lines per page. Zero or omitted uses 200."`
		Include        []string `json:"include,omitempty" description:"glob filters with the same semantics as glob; *.go matches Go filenames at any depth"`
		IncludeIgnored bool     `json:"include_ignored,omitempty" description:"include files excluded by the host search policy; default false"`
	}
	return Func(Definition{
		Name: "grep", Description: `Search text files for a literal query and return newline-separated path:line:text rows. Empty searches return "No matches." Filter files with include globs. Check trailing search warnings for incomplete or skipped results.`,
		OutputSchema: TextSchema(),
		Effects:      []Effect{EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in input) (Result, error) {
		root, err := s.cleanPath(in.Path)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		service, err := s.searchService(ctx, root, in.IncludeIgnored)
		if err != nil {
			return ErrorResult("grep search setup failed: " + err.Error()), nil
		}
		result, err := service.GrepDetailed(ctx, root, clarafs.SearchOptions{Query: in.Query, MatchCase: in.MatchCase, Offset: in.Offset, MaxResults: in.Limit, Include: in.Include})
		if err != nil {
			return ErrorResult("grep: " + err.Error()), nil
		}
		var builder strings.Builder
		for _, hit := range result.Hits {
			fmt.Fprintf(&builder, "%s:%d:%s\n", hit.Path, hit.Line, hit.Text)
		}
		return TextResult(searchText(builder.String(), "No matches.", result.SearchDiagnostics)), nil
	})
}
