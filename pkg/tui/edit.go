package tui

import "strings"

// InputRows wraps text at display width and keeps the byte offset at visible
// cursor coordinates within the returned rows.
func InputRows(text string, at, width, limit int) ([]Row, Cursor) {
	width = max(1, width)
	rows := Wrap(text, width)
	cursorRow := 0
	for i, row := range rows {
		if row.Start <= at {
			cursorRow = i
		}
	}
	column := Width(text[rows[cursorRow].Start:at])
	if column >= width {
		blank := Row{Start: at, End: at}
		rows = append(rows[:cursorRow+1], append([]Row{blank}, rows[cursorRow+1:]...)...)
		cursorRow++
		column = 0
	}
	limit = max(1, limit)
	start := min(max(cursorRow-limit+1, 0), max(0, len(rows)-limit))
	end := min(len(rows), start+limit)
	return rows[start:end], Cursor{Row: cursorRow - start, Column: column}
}

// Range is a half-open interval of bytes in the original, unwrapped text.
type Range struct{ Start, End int }

// HighlightRows accents ordered ranges after wrapping, keeping cursor positions intact.
func (p *Screen) HighlightRows(rows []Row, spans []Range, width int) []string {
	lines := make([]string, len(rows))
	for i, line := range rows {
		for len(spans) > 0 && spans[0].End <= line.Start {
			spans = spans[1:]
		}
		if Width(line.Text) > width {
			lines[i] = Truncate(line.Text, width)
			continue
		}
		lines[i] = p.HighlightRow(line, spans, "")
	}
	return lines
}

func (p *Screen) HighlightRow(line Row, spans []Range, style string) string {
	if !p.Color || len(spans) == 0 || spans[0].Start >= line.End {
		return p.Style(style, line.Text)
	}
	var out strings.Builder
	at := 0
	for _, span := range spans {
		if span.Start >= line.End {
			break
		}
		start, end := max(at, span.Start-line.Start), min(line.End, span.End)-line.Start
		if start < end {
			out.WriteString(p.Style(style, line.Text[at:start]))
			out.WriteString(p.Style(Accent, line.Text[start:end]))
			at = end
		}
	}
	out.WriteString(p.Style(style, line.Text[at:]))
	return out.String()
}
