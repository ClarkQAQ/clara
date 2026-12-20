package agentfs

import (
	"context"
	"encoding/json"
	"io/fs"
	"unicode/utf16"
	"unicode/utf8"

	"clara/pkg/model"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/tool/fs/hashline"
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
type editSource struct {
	revision string
	body     []byte
}
type editRevisions map[string]editSource

// The collaboration editor addresses the previous Markdown in UTF-16 units.
func editRange(ctx context.Context, name string, updated []byte) (uint32, uint32) {
	revisions, _ := ctx.Value(editRevisionsKey{}).(editRevisions)
	before := revisions[name].body
	var start, end uint32
	for len(before) > 0 && len(updated) > 0 {
		r, n := utf8.DecodeRune(before)
		next, m := utf8.DecodeRune(updated)
		if r != next {
			break
		}
		start += uint32(utf16.RuneLen(r))
		before, updated = before[n:], updated[m:]
	}
	for len(before) > 0 && len(updated) > 0 {
		r, n := utf8.DecodeLastRune(before)
		next, m := utf8.DecodeLastRune(updated)
		if r != next {
			break
		}
		before, updated = before[:len(before)-n], updated[:len(updated)-m]
	}
	end = start
	for len(before) > 0 {
		r, n := utf8.DecodeRune(before)
		end += uint32(utf16.RuneLen(r))
		before = before[n:]
	}
	return start, end
}

func (e workspaceEdit) Run(ctx context.Context, call model.ToolCall) (tool.Result, error) {
	var input struct {
		Input string `json:"input"`
	}
	if json.Unmarshal([]byte(call.Input), &input) == nil {
		if patch, err := hashline.Parse(input.Input); err == nil {
			for _, section := range patch.Sections {
				if err := e.validate(section); err != nil {
					return tool.ErrorResult(err.Error()), nil
				}
			}
		}
	}
	return e.Tool.Run(context.WithValue(ctx, editRevisionsKey{}, make(editRevisions)), call)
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
