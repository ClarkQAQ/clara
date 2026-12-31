// Package transfer publishes cross-source operations on the existing verified transfer engine.
package transfer

import (
	"context"
	"encoding/json"
	"strings"

	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/model"
	"clara/pkg/tool"
)

type operation struct{ tool.Tool }

func (op operation) Info() model.ToolInfo {
	i := op.Tool.Info()
	i.Name = "clara__transfer__" + i.Name
	i.Description += " Use full from and to URIs on different sources from clara__source__list."
	return i
}
func (op operation) Run(ctx context.Context, call model.ToolCall) (tool.Result, error) {
	var in struct{ From, To string }
	if err := json.Unmarshal([]byte(call.Input), &in); err != nil {
		return tool.Result{}, err
	}
	if !strings.Contains(in.From, "://") || !strings.Contains(in.To, "://") {
		return tool.ErrorResult("Both from and to must be full source URIs."), nil
	}
	a, err := agentfs.Resolve(in.From, "")
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	b, err := agentfs.Resolve(in.To, "")
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	if a.Scheme == "ssh" {
		a.Scheme = "sftp"
	}
	if b.Scheme == "ssh" {
		b.Scheme = "sftp"
	}
	if a.Scheme == b.Scheme && a.Alias == b.Alias {
		return tool.ErrorResult("For a single source use library operations or shell."), nil
	}
	return agentfs.RunOperation(ctx, op.Tool, op.Info().Name, call)
}
func Tools(files agentfs.Files) []tool.Tool {
	f := files.Tools()
	return []tool.Tool{operation{f.Copy()}, operation{f.Move()}}
}
