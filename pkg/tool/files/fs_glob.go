package files

import (
	"context"
	"strings"

	"clara/pkg/tool"
	clarafs "clara/pkg/tool/fs"
)

func (s *Files) Glob() tool.Tool { return s.glob(false) }

// GlobListing uses the same tab-separated fields as List for each match.
func (s *Files) GlobListing() tool.Tool { return s.glob(true) }

func (s *Files) glob(details bool) tool.Tool {
	type input struct {
		Offset         int    `json:"offset,omitempty" minimum:"0" description:"Number of previous results to skip."`
		Path           string `json:"path,omitempty" description:"search root; defaults to the active working directory"`
		Pattern        string `json:"pattern" minLength:"1" description:"glob: *.go matches filenames recursively; **/*.go includes root and nested files; /internal/*.go is rooted at the logical workspace"`
		Limit          int    `json:"limit,omitempty" minimum:"0" description:"File matches per page. Zero or omitted uses 500."`
		IncludeIgnored bool   `json:"include_ignored,omitempty" description:"include files excluded by the host search policy; default false"`
	}
	return tool.Func(tool.Definition{
		Name: "glob", Description: `Return matching file paths as newline-separated text. Empty searches return "No matching files." Relative patterns with / start at path. * and ? match within a component, [abc] matches characters and ** matches zero or more directories. Check trailing search warnings.`,
		OutputSchema: tool.TextSchema(),
		Effects:      []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in input) (tool.Result, error) {
		root, err := s.cleanPath(in.Path)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		service, err := s.searchService(ctx, root, in.IncludeIgnored)
		if err != nil {
			return tool.ErrorResult("File search setup failed: " + err.Error()), nil
		}
		result, err := service.GlobDetailed(ctx, root, clarafs.GlobOptions{Pattern: in.Pattern, Offset: in.Offset, MaxResults: in.Limit})
		if err != nil {
			return tool.ErrorResult("glob: " + err.Error()), nil
		}
		var builder strings.Builder
		for _, entry := range result.Entries {
			if details {
				writeListingEntry(&builder, entry)
				continue
			}
			builder.WriteString(entry.Path.String())
			builder.WriteString("\n")
		}
		return tool.TextResult(searchText(builder.String(), "No matching files.", result.SearchDiagnostics)), nil
	})
}
