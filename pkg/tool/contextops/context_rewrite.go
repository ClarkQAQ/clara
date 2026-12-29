// Package contextops binds context compression and folding to a host rewrite function.
package contextops

import (
	"context"

	"clara/pkg/tool"
)

func RewriteTools(rewrite func(context.Context, string) (tool.Result, error)) []tool.Tool {
	var tools []tool.Tool
	for _, action := range []string{"compress", "fold"} {
		tools = append(tools, tool.Func(tool.Definition{
			Name: "clara__context__" + action, OutputSchema: tool.TextSchema(),
			Description: "Replace old working context while keeping the active exchange. Compression summarizes earlier messages. Folding leaves a retrieval pointer. Find originals with clara__context__list.",
			Effects:     []tool.Effect{tool.EffectInteraction},
		}, func(ctx context.Context, _ struct{}) (tool.Result, error) { return rewrite(ctx, action) }))
	}
	return tools
}
