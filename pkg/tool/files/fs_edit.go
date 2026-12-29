package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"clara/pkg/model"
	"clara/pkg/tool"
	"golang.org/x/text/unicode/norm"
)

type textEdit struct {
	OldText string `json:"oldText" minLength:"1" description:"Exact, unique text in the original file."`
	NewText string `json:"newText" description:"Replacement text, or an empty string to delete the match."`
}

type editTool struct{ tool.Tool }

// Accept common model spellings before validating the canonical schema.
func (t editTool) Run(ctx context.Context, call model.ToolCall) (tool.Result, error) {
	var args map[string]any
	if json.Unmarshal([]byte(call.Input), &args) == nil && args != nil {
		edits, hasEdits := args["edits"]
		if raw, ok := edits.(string); ok {
			_ = json.Unmarshal([]byte(raw), &edits)
		}
		if one, ok := edits.(map[string]any); ok {
			edits = []any{one}
		}
		oldText, oldOK := args["oldText"]
		newText, newOK := args["newText"]
		if oldOK || newOK {
			list, ok := edits.([]any)
			if hasEdits && !ok {
				return tool.ErrorResult("edit: invalid arguments: edits must be an array of oldText and newText pairs."), nil
			}
			edits = append(list, map[string]any{"oldText": oldText, "newText": newText})
			delete(args, "oldText")
			delete(args, "newText")
		}
		if list, ok := edits.([]any); ok {
			if len(list) == 0 {
				return tool.ErrorResult("edit: invalid arguments: edits must contain at least one replacement."), nil
			}
			for i, value := range list {
				pair, _ := value.(map[string]any)
				old, hasOld := pair["oldText"].(string)
				_, hasNew := pair["newText"].(string)
				if !hasOld || !hasNew {
					return tool.ErrorResult(fmt.Sprintf("edit: invalid arguments: edits[%d] requires oldText and newText strings. Use an empty newText to delete.", i)), nil
				}
				if old == "" {
					return tool.ErrorResult(fmt.Sprintf("edit: invalid arguments: edits[%d].oldText must not be empty.", i)), nil
				}
			}
		}
		if _, canonical := args["edits"].([]any); hasEdits && !canonical || oldOK || newOK {
			args["edits"] = edits
			raw, err := json.Marshal(args)
			if err != nil {
				return tool.Result{}, err
			}
			call.Input = string(raw)
		}
	}
	return t.Tool.Run(ctx, call)
}

func (s *Files) Edit() tool.Tool {
	type input struct {
		Path  string     `json:"path" description:"file path"`
		Edits []textEdit `json:"edits" minItems:"1" description:"Replacements matched against the same original file. Merge overlapping or nested changes into a single replacement."`
	}
	return editTool{tool.Func(tool.Definition{
		Name:        "edit",
		Description: "Edit one file by exact text replacement. Include enough context to make each oldText unique.",
		Effects:     []tool.Effect{tool.EffectWrite}, OutputSchema: tool.TextSchema(),
	}, func(ctx context.Context, in input) (tool.Result, error) {
		target, path, err := s.existingPath(ctx, in.Path)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		unlock, err := s.lockFile(ctx, target)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		defer unlock()
		if _, err := s.rulesFor(ctx, target, false); err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		entry, err := s.service.FS.Stat(ctx, target)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		if !entry.Mode.IsRegular() && !entry.IsLink || entry.IsDir {
			return tool.ErrorResult("Path is not a file."), nil
		}
		raw, err := s.readFile(ctx, target)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		if !utf8.ValidString(raw) || strings.IndexByte(raw, 0) != -1 {
			return tool.ErrorResult("Cannot edit a binary file."), nil
		}
		body, bom := strings.CutPrefix(raw, "\ufeff")
		before := normalizeLF(body)
		after, err := applyTextEdits(before, in.Edits, path)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		content := after
		if i := strings.IndexByte(body, '\n'); i > 0 && body[i-1] == '\r' {
			content = strings.ReplaceAll(content, "\n", "\r\n")
		}
		if bom {
			content = "\ufeff" + content
		}
		if err := ctx.Err(); err != nil {
			return tool.Result{}, err
		}
		if _, err := s.service.Write(ctx, target, []byte(content), entry.Mode.Perm()); err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		if err := ctx.Err(); err != nil {
			return tool.Result{}, err
		}
		trackTaskEdit(ctx, taskEdit{from: target.String(), to: target.String(), before: before, after: after})
		result := tool.TextResult(fmt.Sprintf("Successfully replaced %d block(s) in %s.", len(in.Edits), path))
		details := editDetails(path, before, after)
		result.ScriptValue = result.Content
		return model.WithResponseMetadata(result, details), nil
	})}
}

func normalizeLF(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

func fuzzyText(text string) string {
	text = norm.NFKC.String(text)
	var out strings.Builder
	for line := range strings.SplitAfterSeq(text, "\n") {
		body, newline := strings.CutSuffix(line, "\n")
		out.WriteString(strings.TrimRightFunc(body, func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' }))
		if newline {
			out.WriteByte('\n')
		}
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '\u2018' && r <= '\u201b':
			return '\''
		case r >= '\u201c' && r <= '\u201f':
			return '"'
		case r >= '\u2010' && r <= '\u2015' || r == '\u2212':
			return '-'
		}
		return r
	}, out.String())
}

type textMatch struct {
	index, start, end int
	replacement       string
}

func applyTextEdits(original string, edits []textEdit, path string) (string, error) {
	fuzzy := fuzzyText(original)
	base := original
	for i, edit := range edits {
		edits[i].OldText = normalizeLF(edit.OldText)
		if !strings.Contains(original, edits[i].OldText) && strings.Contains(fuzzy, fuzzyText(edits[i].OldText)) {
			base = fuzzy
		}
	}
	if base != original && strings.HasSuffix(base, "\n") && !strings.HasSuffix(original, "\n") {
		return "", errors.New("cannot preserve unchanged lines after normalization")
	}
	matches := make([]textMatch, len(edits))
	for i, edit := range edits {
		old := edit.OldText
		normalized := fuzzyText(old)
		start := strings.Index(base, old)
		if start < 0 && normalized != "" {
			old = normalized
			start = strings.Index(base, old)
		}
		if start < 0 {
			return "", fmt.Errorf("could not find edits[%d] in %s. Read the current file and match the exact text including whitespace and newlines", i, path)
		}
		if count := strings.Count(fuzzy, normalized); count > 1 {
			return "", fmt.Errorf("found %d occurrences of edits[%d] in %s. Each oldText must be unique. Please provide more context", count, i, path)
		}
		matches[i] = textMatch{i, start, start + len(old), normalizeLF(edit.NewText)}
	}
	slices.SortStableFunc(matches, func(a, b textMatch) int { return a.start - b.start })
	for i := 1; i < len(matches); i++ {
		if matches[i-1].end > matches[i].start {
			return "", fmt.Errorf("edits[%d] and edits[%d] overlap in %s. Merge them into one edit or target disjoint regions", matches[i-1].index, matches[i].index, path)
		}
	}
	updated := replaceMatches(original, base, matches)
	if updated == original {
		return "", fmt.Errorf("no changes made to %s. The replacements produced identical content", path)
	}
	return updated, nil
}

// Only rewrite lines touched by a match. Unmatched lines retain the original
// punctuation, compatibility characters and trailing whitespace.
func replaceMatches(original, base string, matches []textMatch) string {
	var out strings.Builder
	offset := 0
	fuzzy := base != original
	for line := range strings.SplitAfterSeq(original, "\n") {
		length := len(line)
		if fuzzy {
			length = len(base) - offset
			if n := strings.IndexByte(base[offset:], '\n'); n >= 0 {
				length = n + 1
			}
		}
		end := offset + length
		if len(matches) == 0 || matches[0].start >= end {
			out.WriteString(line)
		} else {
			cursor := offset
			for len(matches) > 0 && matches[0].start < end {
				match := matches[0]
				if match.start >= offset {
					out.WriteString(base[cursor:match.start])
					out.WriteString(match.replacement)
				}
				cursor = match.end
				if cursor > end {
					break
				}
				matches = matches[1:]
			}
			if cursor < end {
				out.WriteString(base[cursor:end])
			}
		}
		offset = end
	}
	return out.String()
}
