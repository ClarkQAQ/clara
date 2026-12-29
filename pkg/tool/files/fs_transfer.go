package files

import (
	"context"
	"fmt"

	"clara/pkg/tool"
	"clara/pkg/tool/fs"
)

type transferInput struct {
	From      string `json:"from" minLength:"1" description:"Source path."`
	To        string `json:"to" minLength:"1" description:"Full destination path, including the new file or directory name."`
	Overwrite bool   `json:"overwrite,omitempty" description:"Replace the entire existing target, including destination-only directory entries. Use matching types unless the workspace supports type changes. Omit to fail on conflicts."`
}

func (s *Files) Copy() tool.Tool {
	return s.transfer("copy", "Copy a file or directory tree. Symlinks are unsupported.", "Copied")
}

func (s *Files) Move() tool.Tool {
	return s.transfer("move", "Move or rename a file or directory. Across endpoints, publish the copy first. Remove only verified source entries. On conflict or interruption, inspect the reported paths before retrying.", "Moved")
}

func (s *Files) transfer(name, description, done string) tool.Tool {
	return tool.Func(tool.Definition{
		Name: name, Description: description,
		OutputSchema: tool.TextSchema(),
		Effects:      []tool.Effect{tool.EffectRead, tool.EffectWrite},
	}, func(ctx context.Context, in transferInput) (tool.Result, error) {
		from, err := s.filePath(in.From)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		to, err := s.filePath(in.To)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		opts := fs.TransferOptions{Move: name == "move", Overwrite: in.Overwrite}
		if err := s.service.Transfer(ctx, from, to, opts); err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return tool.TextResult(fmt.Sprintf("%s %s to %s.", done, in.From, in.To)), nil
	})
}
