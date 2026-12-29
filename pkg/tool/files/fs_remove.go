package files

import (
	"context"

	"clara/pkg/tool"
	clarafs "clara/pkg/tool/fs"
)

func (s *Files) Remove() tool.Tool {
	type input struct {
		Path      string `json:"path" description:"file or directory path"`
		Recursive bool   `json:"recursive,omitempty" description:"allow recursive directory removal"`
	}
	return tool.Func(tool.Definition{
		Name: "remove", Description: "Delete a file or directory.",
		OutputSchema: tool.TextSchema(),
		Effects:      []tool.Effect{tool.EffectDelete},
	}, func(ctx context.Context, in input) (tool.Result, error) {
		target, err := s.cleanPath(in.Path)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		if err := s.service.FS.Remove(ctx, target, clarafs.RemoveOptions{Recursive: in.Recursive}); err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return tool.TextResult("Removed " + target.String()), nil
	})
}
