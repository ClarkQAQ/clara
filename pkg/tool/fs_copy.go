package tool

import (
	"context"
	"fmt"
)

func (s *Files) Copy() Tool {
	type input struct {
		From string `json:"from" description:"source path"`
		To   string `json:"to" description:"Destination path. Existing files are not overwritten."`
	}
	return Func(Definition{
		Name: "copy", Description: "Copy a file or directory tree. Symlinks are unsupported.",
		OutputSchema: TextSchema(),
		Effects:      []Effect{EffectRead, EffectWrite},
	}, func(ctx context.Context, in input) (Result, error) {
		from, err := s.cleanPath(in.From)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		to, err := s.cleanPath(in.To)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		if err := s.service.Copy(ctx, from, to); err != nil {
			return ErrorResult(err.Error()), nil
		}
		return TextResult(fmt.Sprintf("Copied %s to %s.", from, to)), nil
	})
}
