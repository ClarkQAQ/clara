package tool

import (
	"context"
	"fmt"
	"strings"

	clarafs "clara/pkg/tool/fs"
)

type directoryPager interface {
	// Return handled=false for paths that require the ordinary directory listing.
	ReadDirPage(ctx context.Context, path clarafs.Path, offset, limit int) (entries []clarafs.Entry, total int, handled bool, err error)
}

func (s *Files) listPage(ctx context.Context, path clarafs.Path, offset, limit int) ([]clarafs.Entry, int, error) {
	if pager, ok := s.service.FS.(directoryPager); ok {
		entries, total, handled, err := pager.ReadDirPage(ctx, path, offset, limit)
		if handled || err != nil {
			return entries, total, err
		}
	}
	entries, err := s.service.FS.ReadDir(ctx, path)
	total := len(entries)
	entries = entries[min(total, offset):]
	return entries[:min(len(entries), limit)], total, err
}

func (s *Files) List() Tool {
	type input struct {
		Offset int    `json:"offset,omitempty" minimum:"0" description:"Number of previous results to skip."`
		Path   string `json:"path,omitempty" description:"Directory to list. Omit for the working directory."`
		Limit  int    `json:"limit,omitempty" minimum:"0" description:"Entries per page. Zero or omitted uses 200."`
	}
	return Func(Definition{
		Name: "list", Description: "List one directory as text with tab-separated path, type and byte size per entry. Follow the reported offset for more entries.",
		OutputSchema: TextSchema(),
		Effects:      []Effect{EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in input) (Result, error) {
		target, err := s.cleanPath(in.Path)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 200
		}
		entries, total, err := s.listPage(ctx, target, in.Offset, limit)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		var builder strings.Builder
		if in.Offset > 0 && in.Offset >= total {
			return TextResult("No further entries."), nil
		}
		for _, entry := range entries {
			kind := "file"
			if entry.IsDir {
				kind = "dir"
			}
			fmt.Fprintf(&builder, "%s\t%s\t%d\n", entry.Path, kind, entry.Size)
		}
		if next := in.Offset + len(entries); next < total {
			fmt.Fprintf(&builder, "… %d more entries. Continue with offset=%d\n", total-next, next)
		}
		if builder.Len() == 0 {
			return TextResult("Directory is empty."), nil
		}
		return TextResult(strings.TrimSpace(builder.String())), nil
	})
}
