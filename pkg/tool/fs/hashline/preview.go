package hashline

import (
	"fmt"
	"strings"

	clarafs "clara/pkg/tool/fs"
)

const (
	// MaxPreviewLines bounds the numbered lines returned by one edit.
	MaxPreviewLines = 80
	// MaxPreviewBytes bounds the text of previews and line mappings in one edit.
	MaxPreviewBytes = 32 << 10
	previewContext  = 3
)

type lineRange struct {
	first int
	last  int
}

type lineShift struct {
	lineRange
	delta int
}

type editAnchors struct {
	seen      map[int]bool
	unchanged []lineShift
	affected  []lineRange
}

func sectionFocus(section Section) lineRange {
	if len(section.Ops) == 0 {
		return lineRange{1, 1}
	}
	first := max(1, section.Ops[0].Start)
	return lineRange{first, max(first, section.Ops[0].End)}
}

func refreshAnchors(path clarafs.Path, focus lineRange, err error) *AnchorError {
	first := max(1, focus.first)
	return &AnchorError{Path: path, Line: first, Limit: max(1, focus.last-first+1), Err: err}
}

func (r *Result) previewEdit(file *Prepared, content string) []int {
	text, err := ParseText(content)
	if err != nil || len(content) > MaxFileBytes {
		return nil
	}
	file.Lines = len(text.Lines)
	var body strings.Builder
	visible := r.previewRows(&body, text.Lines, file.anchors.affected)
	if file.NoChange {
		// The existing snapshot already has its original line numbers.
		if file.MoveTo != "" {
			for line := range file.anchors.seen {
				visible = append(visible, line)
			}
		}
	} else {
		visible = append(visible, r.mappedLines(&body, file.anchors, file.Lines)...)
	}
	file.preview = body.String()
	return visible
}

func (r *Result) previewRows(body *strings.Builder, lines []string, affected []lineRange) []int {
	var visible []int
	last := 0
	for _, changed := range affected {
		first := max(last+1, changed.first-previewContext)
		last = min(len(lines), changed.last+previewContext)
		for line := first; line <= last; line++ {
			if r.PreviewLines >= MaxPreviewLines || MaxPreviewBytes-r.PreviewBytes < len("\n1:") {
				return visible
			}
			prefix := fmt.Sprintf("\n%d:", line)
			row := lines[line-1]
			if len(prefix)+len(row) > MaxPreviewBytes-r.PreviewBytes {
				continue
			}
			body.WriteString(prefix)
			body.WriteString(row)
			r.PreviewLines++
			r.PreviewBytes += len(prefix) + len(row)
			visible = append(visible, line)
		}
	}
	return visible
}

func (r *Result) mappedLines(body *strings.Builder, anchors editAnchors, lineCount int) []int {
	if len(anchors.seen) == 0 {
		return nil
	}
	var visible []int
	for _, shift := range anchors.unchanged {
		last := min(shift.last, lineCount-shift.delta)
		for line := shift.first; line <= last; line++ {
			if !anchors.seen[line] {
				continue
			}
			first := line
			for line < last && anchors.seen[line+1] {
				line++
			}
			if shift.delta != 0 {
				mapping := fmt.Sprintf("\nPreviously read lines %d-%d are now %d-%d.", first, line, first+shift.delta, line+shift.delta)
				if len(mapping) > MaxPreviewBytes-r.PreviewBytes {
					continue
				}
				body.WriteString(mapping)
				r.PreviewBytes += len(mapping)
			}
			for known := first; known <= line; known++ {
				visible = append(visible, known+shift.delta)
			}
		}
	}
	return visible
}
