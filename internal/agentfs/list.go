package agentfs

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	corefs "clara-code/pkg/tool/fs"
)

type listInput struct {
	Path   string `json:"path,omitempty" description:"Directory path inside the workspace. / is the workspace root."`
	Limit  int    `json:"limit,omitempty" description:"Maximum entries, default 200. For /mnt/index, default and maximum 50."`
	Cursor string `json:"cursor,omitempty" description:"For /mnt/index, pass the next_cursor from the previous list result."`
}

func (f *fileTools) list(base tool.Tool) tool.Tool {
	return tool.Func(tool.Definition{
		Name: "list", Description: "List one directory with names, types, and sizes. For long-term memory, list /mnt/index and continue with next_cursor.",
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in listInput) (tool.Result, error) {
		target, err := f.storage.target(corefs.Path(in.Path))
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		if target.Scheme == "local" && target.Path == IndexRoot {
			return f.storage.listMemory(ctx, in)
		}
		if in.Cursor != "" {
			return tool.ErrorResult("A list cursor is only supported for /mnt/index."), nil
		}
		payload, err := json.Marshal(in)
		if err != nil {
			return tool.Result{}, err
		}
		return base.Run(ctx, model.ToolCall{Input: string(payload)})
	})
}

func (f Files) listMemory(ctx context.Context, in listInput) (tool.Result, error) {
	namespace := f.namespace()
	entry, err := namespace.lookup(IndexRoot)
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	page, err := namespace.storage(entry).ListIndexPage(ctx, f.Account, in.Cursor, in.Limit)
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	if len(page.Files) == 0 {
		return tool.TextResult("Directory is empty."), nil
	}
	var result strings.Builder
	for _, file := range page.Files {
		location := Target{Scheme: "local", Path: path.Join(entry.virtual, file.Path)}
		fmt.Fprintf(&result, "%s\tfile\t%d\n", location.String(), file.Size)
	}
	if page.NextCursor != "" {
		fmt.Fprintf(&result, "next_cursor: %s", page.NextCursor)
	}
	return tool.TextResult(strings.TrimSuffix(result.String(), "\n")), nil
}
