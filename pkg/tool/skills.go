package tool

import (
	"context"
	"errors"
	"io"
	"strings"

	"clara/pkg/tool/fs"
	"clara/pkg/util/errs"
)

// ReadSkill loads one skill from the catalog configured by the host.
func ReadSkill(storage fs.Reader, catalog map[string]fs.Path) Tool {
	paths := make(map[string]fs.Path, len(catalog))
	for name, path := range catalog {
		paths[name] = path
	}
	reader := fs.At(storage, "/")
	return Func(Definition{Name: "read_skill", Description: "Load the instructions for one available skill.", Effects: []Effect{EffectRead}, ParallelSafe: true},
		func(ctx context.Context, input struct {
			Name string `json:"name"`
		}) (Result, error) {
			path, ok := paths[strings.TrimSpace(input.Name)]
			if !ok {
				return Result{}, errs.ErrNotFound
			}
			file, err := reader.Open(ctx, path)
			if err != nil {
				return Result{}, err
			}
			data, err := io.ReadAll(file)
			if err := errors.Join(err, file.Close()); err != nil {
				return Result{}, err
			}
			return TextResult(string(data)), nil
		})
}
