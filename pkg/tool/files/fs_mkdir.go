package files

import (
	"context"

	"clara/pkg/tool"
	"clara/pkg/tool/fs"
)

func (s *Files) Mkdir() tool.Tool {
	type input struct {
		Path    string `json:"path" description:"Directory path."`
		Parents bool   `json:"parents,omitempty" description:"Create missing parents and allow an existing directory."`
	}
	return tool.Func(tool.Definition{
		Name: "mkdir", Description: "Create a directory.", OutputSchema: tool.TextSchema(), Effects: []tool.Effect{tool.EffectWrite},
	}, func(ctx context.Context, in input) (tool.Result, error) {
		name, err := s.filePath(in.Path)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		if in.Parents {
			err = s.service.FS.MkdirAll(ctx, name, 0o755)
		} else {
			err = fs.Mkdir(ctx, s.service.FS, name, 0o755)
		}
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return tool.TextResult("Directory ready: " + in.Path), nil
	})
}
