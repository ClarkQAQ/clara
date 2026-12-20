package tool

import (
	"context"

	"clara/pkg/core"
)

// ReadOutput retrieves saved text without repeating the originating operation.
func ReadOutput() Tool {
	return Func(Definition{
		Name: "read_output", Description: "Continue a saved result from its exact UTF-8 byte offset. Reuse the same ref. Omit offset to start over. Never rerun a command to recover its output.",
		Effects: []Effect{EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in struct {
		Ref    string `json:"ref"`
		Offset int    `json:"offset,omitempty"`
	}) (Result, error) {
		limits := core.ToolLimitsFrom(ctx)
		if limits.Store == nil {
			return ErrorResult("Output storage is unavailable."), nil
		}
		text, err := limits.Store.Get(ctx, in.Ref)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		page, err := core.OutputPage(text, in.Ref, in.Offset, limits.OutputBytes)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		result := TextResult(page)
		result.Paged = true
		return result, nil
	})
}
