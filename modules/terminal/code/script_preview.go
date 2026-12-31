package terminal

import (
	"cmp"
	"strings"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
)

// Cache the formatted source separately from the changing count and elapsed time.
func (p *painter) scriptSourceRows(code string, width int) []string {
	var lines []string
	if p.outputsExpanded {
		lines = strings.Split(code, "\n")
	} else {
		room := width - tui.Width(scriptTitle) - 1
		if room < 2 {
			return []string{p.Style(tui.Bold, tui.Truncate(scriptTitle, width))}
		}
		lines = scriptPreviewLines(code, room, width)
	}
	heading := []tui.Span{{Text: scriptTitle, Style: tui.Bold}, {Text: "(", Style: tui.Dim}}
	var rows []string
	for i, line := range lines {
		heading = append(heading, tui.Span{Text: line, Style: tui.Accent})
		if i == len(lines)-1 {
			heading = append(heading, tui.Span{Text: ")", Style: tui.Dim})
		}
		rows = append(rows, p.SpanRows(heading, width)...)
		heading = nil
	}
	return rows
}

func scriptPreviewLines(code string, first, width int) []string {
	var lines []string
	for line := range strings.SplitSeq(strings.TrimSpace(code), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if len(lines) == 2 {
			lines[1] = tui.Truncate(lines[1]+"…", width-1)
			break
		}
		if len(lines) == 0 {
			// Leave room for ')' if the script fits on a single row.
			line = tui.Truncate(line, first+width)
			if end := tui.Wrap(line, first-1)[0].End; end < len(line) {
				lines = append(lines, line[:end])
				line = line[end:]
			}
		}
		lines = append(lines, tui.Truncate(line, width-1))
	}
	if len(lines) == 0 {
		return []string{""}
	}
	return lines
}

func (p *painter) scriptResultPreview(parent session.ToolActivity, calls []session.ToolActivity) (string, string) {
	if failure := cmp.Or(parent.OutputSaveError, parent.DetailSaveError, parent.Error); failure != "" {
		return tui.SingleLine(failure), tui.Red
	}
	if parent.OutputIncomplete {
		return "Output may be incomplete.", tui.Dim
	}
	preview := p.previewLines == nil || *p.previewLines > 0
	var live string
	for _, c := range calls {
		failure := cmp.Or(c.OutputSaveError, c.DetailSaveError, c.Error)
		switch {
		case c.Status == "failed":
			failure = cmp.Or(failure, c.Status)
		case c.OutputIncomplete || c.Status == "cancelled":
			return tui.SingleLine(c.Name + " · " + cmp.Or(failure, "incomplete")), tui.Dim
		}
		if failure != "" {
			failure = strings.TrimSpace(strings.TrimPrefix(failure, c.Name+":"))
			return tui.SingleLine(c.Name + " · " + failure), tui.Red
		}
		if preview && parent.Active() && c.Shell() && c.Output != "" && (live == "" || c.Active()) {
			live = strings.TrimSpace(c.Output)
		}
	}
	if live != "" {
		return tui.Clean(live[strings.LastIndexByte(live, '\n')+1:]), tui.Dim
	}
	if !preview {
		return "", tui.Dim
	}
	first, _, more := strings.Cut(strings.TrimSpace(parent.Output), "\n")
	if more || parent.Omitted > 0 || parent.ResultBytes > int64(len(parent.Output)) {
		first += "…"
	}
	return tui.Clean(first), tui.Dim
}
