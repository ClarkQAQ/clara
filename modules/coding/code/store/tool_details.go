package code

import (
	"context"
	"encoding/json"
	"strings"

	"clara/pkg/model"
)

// Keep the usual activity and ACP previews small. Only text that would be
// lost needs a separate immutable copy.
func (s *Store) saveToolText(a *ToolActivity, ref *string, full, preview string) {
	if s == nil || *ref != "" || full == preview || full == "" {
		return
	}
	key, err := s.Put(context.Background(), full)
	if err != nil {
		a.DetailSaveError = err.Error()
		return
	}
	*ref = key
}

func (s *Store) SaveToolArguments(a *ToolActivity, input string) {
	s.saveToolText(a, &a.ArgumentsRef, input, a.Arguments)
}

// SaveToolResult preserves the actual call's range, including self-paged tools
// like read. Generic paging has already stored the unabridged text.
func (s *Store) SaveToolResult(a *ToolActivity, result model.ToolResultContent) {
	var text string
	ref, preview := &a.OutputRef, a.Output
	if failure, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result.Result); ok && failure.Error != nil {
		text = failure.Error.Error()
		ref, preview = &a.ErrorRef, a.Error
	} else if body, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Result); ok {
		text = body.Text
	} else if media, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](result.Result); ok {
		text = media.Text
	}
	if original := result.OriginalOutput; original.Bytes != 0 {
		*ref, a.ResultBytes = original.Ref, original.Bytes
		if original.SaveError != "" {
			a.DetailSaveError = original.SaveError
		}
		return
	}
	s.saveToolText(a, ref, text, preview)
}

// A nearly full turn can shorten even an otherwise complete event preview.
func (s *Store) boundedTool(a ToolActivity, limit int) ToolActivity {
	b := a.Bounded(limit)
	if s == nil || a.DisplayBytes() <= limit {
		return b
	}
	s.SaveToolArguments(&b, a.Arguments)
	if !a.OutputKnown {
		s.saveToolText(&b, &b.OutputRef, a.Output, b.Output)
		s.saveToolText(&b, &b.ErrorRef, a.Error, b.Error)
	}
	return b
}

// DisplayToolActivity fills a rendering copy only. Do not put the expanded
// fields back in a checkpoint, a model message or an ACP activity.
func DisplayToolActivity(home string, a ToolActivity, expanded bool) ToolActivity {
	if a.Status == "cancelled" || !a.OutputKnown && a.OutputRef == "" && a.Omitted > 0 {
		a.OutputIncomplete = true
	}
	if a.DetailSaveError != "" {
		a.OutputIncomplete, a.OutputSaveError = true, a.DetailSaveError
	}
	load := func(ref string, dest *string) {
		text, err := (&Store{home: home}).Get(context.Background(), ref)
		if err != nil {
			a.OutputIncomplete = true
			return
		}
		*dest = text
	}
	if expanded || a.Name == "codemode" {
		if a.ArgumentsRef != "" {
			load(a.ArgumentsRef, &a.Arguments)
		} else if strings.HasPrefix(strings.TrimSpace(a.Arguments), "{") && !json.Valid([]byte(a.Arguments)) {
			a.OutputIncomplete = true
		}
	}
	if !expanded {
		if a.ResultBytes > 0 && a.OutputRef != "" && a.Omitted == 0 {
			a.Omitted = 1
		}
		return a
	}
	if a.ErrorRef != "" {
		load(a.ErrorRef, &a.Error)
	}
	if !a.OutputKnown && a.OutputRef == "" {
		if a.ResultBytes > 0 && a.ErrorRef == "" {
			a.OutputIncomplete = true
		} else if a.Output != "" && a.Omitted == 0 {
			a.OutputKnown, a.OutputBytes = true, int64(len(a.Output))
		}
		return a
	}
	if !a.OutputKnown || a.Omitted != 0 || a.OutputBytes != int64(len(a.Output)) {
		body, err := CommandOutput(context.Background(), home, a)
		if err != nil || int64(len(body)) < max(a.ResultBytes, a.OutputBytes) {
			a.OutputIncomplete = true
			return a
		}
		a.Output, a.Omitted = body, 0
		a.OutputKnown, a.OutputBytes = true, int64(len(body))
	}
	if a.Name == "codemode" && a.Status == "failed" && a.Output != "" {
		a.Error = a.Output
	}
	return a
}
