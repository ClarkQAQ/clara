package files

import (
	"context"
	"fmt"
	"time"

	"clara/pkg/tool"
	clarafs "clara/pkg/tool/fs"
)

func (s *Files) Stat() tool.Tool {
	type input struct {
		Path string `json:"path" description:"file or directory path"`
	}
	return tool.Func(tool.Definition{
		Name: "stat", Description: "Return path, byte size, mode, modified time (RFC3339 with fractional seconds) and kind as text.",
		OutputSchema: tool.TextSchema(),
		Effects:      []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in input) (tool.Result, error) {
		target, err := s.cleanPath(in.Path)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		entry, err := s.service.FS.Stat(ctx, target)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return tool.TextResult(fmt.Sprintf("%s\nsize: %d\nmode: %s\nmodified: %s\nkind: %s",
			entry.Path, entry.Size, entry.Mode, entry.ModTime.Format(time.RFC3339Nano), kind(entry))), nil
	})
}

func kind(entry clarafs.Entry) string {
	if entry.IsDir {
		return "directory"
	}
	return "file"
}
