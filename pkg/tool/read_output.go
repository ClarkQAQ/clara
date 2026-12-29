package tool

import (
	"context"

	"clara/pkg/core"
)

// ReadOutput retrieves saved text without repeating the originating operation.
func ReadOutput() Tool {
	return Func(Definition{
		Name: "read_output", Description: "Read one page of saved text. Reuse the same ref and the reported byte offset. Never rerun a command to recover output.",
		OutputSchema: TextSchema(),
		Effects:      []Effect{EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in struct {
		Ref    string `json:"ref" description:"Exact saved output reference, e.g. fullOutputPath from shell."`
		Offset int    `json:"offset,omitempty" minimum:"0" description:"Zero-based UTF-8 byte position. Omit to start over."`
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
