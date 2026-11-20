package agentfs

import (
	"context"
	"encoding/json"
	"io/fs"

	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	corefs "clara-code/pkg/tool/fs"
	"clara-code/pkg/tool/fs/hashline"
)

func (f *fileTools) Edit() tool.Tool { return f.describePaths(f.scopeEdit(f.Files.Edit())) }

func (f *fileTools) scopeEdit(item tool.Tool) tool.Tool {
	return workspaceEdit{Tool: item, storage: f.storage}
}

type workspaceEdit struct {
	tool.Tool
	storage Files
}

type editRevisionsKey struct{}

func (e workspaceEdit) Run(ctx context.Context, call model.ToolCall) (tool.Result, error) {
	var input struct {
		Input string `json:"input"`
	}
	if json.Unmarshal([]byte(call.Input), &input) == nil {
		if patch, err := hashline.Parse(input.Input); err == nil {
			for _, section := range patch.Sections {
				if len(patch.Sections) > 1 && OperationID(ctx) != "" {
					target, err := e.storage.target(corefs.Path(section.Path))
					if err == nil && target.Scheme == "local" && pathIn(target.Path, WikiRoot) {
						return tool.ErrorResult("Edit one knowledge page at a time."), nil
					}
				}
				if err := e.validate(section); err != nil {
					return tool.ErrorResult(err.Error()), nil
				}
			}
		}
	}
	return e.Tool.Run(context.WithValue(ctx, editRevisionsKey{}, make(map[string]string)), call)
}

// A combined edit and move creates a new file before removing the source.
// Preflight these operations with the same boundary as a plain move.
func (e workspaceEdit) validate(section hashline.Section) error {
	if !section.File.Remove && section.File.MoveTo == "" {
		return nil
	}
	source, err := e.storage.target(corefs.Path(section.Path))
	if err != nil {
		return err
	}
	var from mountEntry
	if source.Scheme == "local" {
		from, err = e.storage.namespace().lookup(source.Path)
		if err != nil {
			return err
		}
		if from.protected {
			return fs.ErrPermission
		}
	}
	if section.File.MoveTo == "" {
		return nil
	}
	destination, err := e.storage.target(corefs.Path(section.File.MoveTo))
	if err != nil {
		return err
	}
	if source.Scheme != destination.Scheme || source.Alias != destination.Alias {
		return fs.ErrPermission
	}
	if source.Scheme == "local" {
		to, err := e.storage.namespace().lookup(destination.Path)
		if err != nil {
			return err
		}
		return allowMove(from, to)
	}
	return nil
}
