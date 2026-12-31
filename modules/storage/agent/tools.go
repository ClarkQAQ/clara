// Package library binds account-only file operations to the Cloud tool surface.
package library

import (
	"context"
	"encoding/json"

	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/model"
	"clara/pkg/tool"
)

type operation struct {
	tool.Tool
	action string
}

func (o operation) Info() model.ToolInfo {
	i := o.Tool.Info()
	i.Name = "clara__library__" + o.action
	return i
}

func (o operation) Run(ctx context.Context, call model.ToolCall) (tool.Result, error) {
	return agentfs.RunOperation(ctx, o.Tool, "clara__library__"+o.action, call)
}

type listing struct {
	Path    string `json:"path,omitempty" description:"Library directory, e.g. local:///mnt or local:///shared."`
	Query   string `json:"query,omitempty" description:"Search names, paths, descriptions, titles and tags."`
	Type    string `json:"type,omitempty" description:"OKF type, e.g. page, skill or memory."`
	Pattern string `json:"pattern,omitempty" description:"Recursive file path pattern, e.g. **/*.md. Use separately from query and type."`
	Cursor  string `json:"cursor,omitempty" description:"Continue a metadata search using next_cursor."`
	Offset  int    `json:"offset,omitempty" minimum:"0"`
	Limit   int    `json:"limit,omitempty" minimum:"0"`
}

func (s *Service) Tools(j turnstate.Job, files agentfs.Files) []tool.Tool {
	return append(fileTools(files), s.listTrash(j), s.restoreTrash(j))
}

func (s *Service) ChildTools(j turnstate.Job, files agentfs.Files, writable bool) []tool.Tool {
	all := fileTools(files)
	items := make([]tool.Tool, 0, len(all)+1)
	for _, item := range all {
		if writable || item.Info().Effect == tool.EffectRead {
			items = append(items, item)
		}
	}
	return append(items, s.listTrash(j))
}

func fileTools(files agentfs.Files) []tool.Tool {
	files.RemoteAllowed = false
	files.CwdSource = nil
	files.Cwd = agentfs.WorkspaceCwd("", files.LocalRoot)
	f := files.Tools()
	list := tool.Func(tool.Definition{Name: "clara__library__list", Description: "List directory entries with sizes, search indexed metadata by query or type, or find paths by pattern. Continue metadata searches with cursor and directory or pattern results with offset.", Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true, OutputSchema: tool.UnionSchema(tool.TextSchema(), f.Search().Info().OutputSchema)}, func(ctx context.Context, in listing) (tool.Result, error) {
		var t tool.Tool
		var input any
		switch {
		case in.Query != "" || in.Type != "" || in.Cursor != "":
			if in.Pattern != "" || in.Offset != 0 || in.Limit != 0 {
				return tool.ErrorResult("Use cursor alone to page a metadata search. Use pattern separately."), nil
			}
			t = f.Search()
			input = map[string]any{"path": in.Path, "type": in.Type, "query": in.Query, "cursor": in.Cursor}
		case in.Pattern != "":
			t = f.Glob()
			input = map[string]any{"path": in.Path, "pattern": in.Pattern, "offset": in.Offset, "limit": in.Limit}
		default:
			t = f.List()
			input = map[string]any{"path": in.Path, "offset": in.Offset, "limit": in.Limit}
		}
		raw, err := json.Marshal(input)
		if err != nil {
			return tool.Result{}, err
		}
		return agentfs.RunOperation(ctx, t, "clara__library__list", model.ToolCall{Input: string(raw)})
	})
	return []tool.Tool{list, operation{f.Grep(), "search"}, operation{f.Stat(), "stat"}, operation{f.Mkdir(), "mkdir"}, operation{f.Copy(), "copy"}, operation{f.Move(), "move"}, operation{f.Remove(), "remove"}}
}
