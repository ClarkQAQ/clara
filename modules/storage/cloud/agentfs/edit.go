package agentfs

import (
	"context"
	"unicode/utf16"
	"unicode/utf8"

	"clara/pkg/model"
	"clara/pkg/tool"
)

func (f *fileTools) Edit() tool.Tool { return f.describePaths(f.scopeEdit(f.Files.Edit())) }

func (f *fileTools) scopeEdit(item tool.Tool) tool.Tool {
	return workspaceEdit{Tool: item}
}

type workspaceEdit struct {
	tool.Tool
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
	return e.Tool.Run(context.WithValue(ctx, editRevisionsKey{}, make(editRevisions)), call)
}
