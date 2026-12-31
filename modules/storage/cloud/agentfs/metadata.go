package agentfs

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"time"

	"clara/internal/selected/storage/cloud"
	"clara/pkg/model"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
)

type statInput struct {
	Path string `json:"path" description:"File or directory path."`
}

type statResult struct {
	ID           string         `json:"id,omitempty"`
	Path         string         `json:"path"`
	Kind         string         `json:"kind"`
	Size         int64          `json:"size"`
	Mode         string         `json:"mode"`
	Modified     time.Time      `json:"modified"`
	Meta         map[string]any `json:"meta"`
	MetaRevision int64          `json:"meta_revision"`
}

func entryResult(entry blob.Entry) statResult {
	kind := "file"
	if entry.Mode.IsDir() {
		kind = "directory"
	}
	meta := entry.Meta
	if meta == nil {
		meta = map[string]any{}
	}
	return statResult{ID: entry.ID, Path: (Target{Scheme: "local", Path: entry.Path}).String(), Kind: kind,
		Size: entry.Size, Mode: entry.Mode.String(), Modified: entry.Modified, Meta: meta, MetaRevision: entry.MetaRevision}
}

type accountTool struct {
	tool.Tool
	remote  tool.Tool
	storage Files
}

func (f *fileTools) stat() tool.Tool {
	definition := tool.Definition{Name: "stat", OutputSchema: tool.ResultSchema[statResult](), Description: "Show a file or directory's metadata, including account metadata and its revision.",
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true}
	if f.storage.RemoteAllowed {
		definition.Description += " Remote paths return text."
		definition.OutputSchema = tool.UnionSchema(definition.OutputSchema, tool.TextSchema())
	}
	return accountTool{Tool: tool.Func(definition, f.storage.stat), remote: f.Files.Stat(), storage: f.storage}
}

func (s accountTool) Run(ctx context.Context, call model.ToolCall) (tool.Result, error) {
	var in statInput
	if json.Unmarshal([]byte(call.Input), &in) == nil {
		if target, err := s.storage.target(corefs.Path(in.Path)); err == nil && target.Scheme != "local" {
			return s.remote.Run(ctx, call)
		}
	}
	return s.Tool.Run(ctx, call)
}

func (f Files) stat(ctx context.Context, in statInput) (tool.Result, error) {
	entry, err := f.localEntry(ctx, in.Path, f.namespace().Stat)
	return statToolResult(ctx, entry, err)
}

func (f *fileTools) SetMeta() tool.Tool {
	type input struct {
		Path         string         `json:"path" description:"Account file or directory path."`
		Meta         map[string]any `json:"meta" description:"Metadata keys to update. Use null to remove a key."`
		BaseRevision *int64         `json:"base_revision" description:"Current meta_revision from stat."`
	}
	return f.describePaths(tool.Func(tool.Definition{Name: "set_meta", OutputSchema: tool.ResultSchema[statResult](), Description: "Update metadata of an account file or directory. Read stat first and supply its meta_revision.", Effects: []tool.Effect{tool.EffectWrite}},
		func(ctx context.Context, in input) (tool.Result, error) {
			if in.BaseRevision == nil {
				return tool.ErrorResult("A base_revision from stat is required."), nil
			}
			entry, err := f.storage.localEntry(ctx, in.Path, func(ctx context.Context, name string) (blob.Entry, error) {
				return f.storage.namespace().PatchMeta(ctx, name, in.Meta, *in.BaseRevision)
			})
			return statToolResult(ctx, entry, err)
		}))
}

func (f *fileTools) mkdir() tool.Tool {
	type input struct {
		Path    string `json:"path" description:"Directory path."`
		Parents bool   `json:"parents,omitempty" description:"Create missing parents and allow an existing directory."`
	}
	definition := tool.Definition{Name: "mkdir", OutputSchema: tool.ResultSchema[statResult](), Description: "Create a directory.", Effects: []tool.Effect{tool.EffectWrite}}
	if f.storage.RemoteAllowed {
		definition.Description += " Remote paths return text."
		definition.OutputSchema = tool.UnionSchema(definition.OutputSchema, tool.TextSchema())
	}
	base := tool.Func(definition,
		func(ctx context.Context, in input) (tool.Result, error) {
			namespace := f.storage.namespace()
			entry, err := f.storage.localEntry(ctx, in.Path, func(ctx context.Context, name string) (blob.Entry, error) {
				if err := namespace.Mkdir(ctx, name, 0755, in.Parents); err != nil {
					return blob.Entry{}, err
				}
				return namespace.Stat(ctx, name)
			})
			return statToolResult(ctx, entry, err)
		})
	return accountTool{Tool: base, remote: f.Files.Mkdir(), storage: f.storage}
}

func (f Files) localEntry(ctx context.Context, raw string, run func(context.Context, string) (blob.Entry, error)) (blob.Entry, error) {
	target, err := f.target(corefs.Path(raw))
	if err != nil {
		return blob.Entry{}, err
	}
	if target.Scheme != "local" {
		return blob.Entry{}, fmt.Errorf("%w: path must be in local account storage", fs.ErrInvalid)
	}
	return run(ctx, target.Path)
}

func statToolResult(ctx context.Context, entry blob.Entry, err error) (tool.Result, error) {
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	entry.Modified = inTimezone(ctx, entry.Modified)
	data, err := json.Marshal(entryResult(entry))
	if err != nil {
		return tool.Result{}, err
	}
	return tool.TextResult(string(data)), nil
}
