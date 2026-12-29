package terminal

import "strings"

type cursorPosition struct {
	row, column int
}

type layout struct {
	rows   []string
	cursor *cursorPosition
}

func (v *layout) append(other layout) {
	if other.cursor != nil {
		v.cursor = &cursorPosition{row: len(v.rows) + other.cursor.row, column: other.cursor.column}
	}
	v.rows = append(v.rows, other.rows...)
}

func (v layout) prepend(rows []string) layout {
	if v.cursor != nil {
		v.cursor = &cursorPosition{row: len(rows) + v.cursor.row, column: v.cursor.column}
	}
	v.rows = append(rows, v.rows...)
	return v
}

func (v layout) slice(start, end int) layout {
	start = min(max(0, start), len(v.rows))
	end = min(max(start, end), len(v.rows))
	if v.cursor != nil {
		if v.cursor.row >= start && v.cursor.row < end {
			v.cursor = &cursorPosition{row: v.cursor.row - start, column: v.cursor.column}
		} else {
			v.cursor = nil
		}
	}
	v.rows = v.rows[start:end]
	return v
}

func inputPrefix(width int) string {
	if width < 4 {
		return ""
	}
	return "❯ "
}

func (p *painter) inputLayout(e editor, placeholder string, limit int) layout {
	return p.inputLayoutWithPrefix(e, placeholder, limit, inputPrefix(p.width))
}

func (p *painter) inputBox(e editor, placeholder, suffix string, limit, borders int) layout {
	if suffix != "" {
		placeholder = ""
	}
	view := p.inputLayout(e, placeholder, limit)
	if suffix != "" {
		// Wrap after the real cursor. A wide first glyph may need the next
		// row, but must not move the cursor away from the typed prefix.
		indent := widthOf(inputPrefix(p.width))
		width := max(1, p.width-indent)
		used := view.cursor.column - indent
		lines := wrap(strings.Repeat(" ", used)+suffix, width)
		view.rows[view.cursor.row] += p.style(dim, truncate(lines[0].text[used:], width-used))
		for _, line := range lines[1:] {
			if len(view.rows) >= limit {
				break
			}
			view.rows = append(view.rows, strings.Repeat(" ", indent)+p.style(dim, truncate(line.text, width)))
		}
	}
	border := p.style(dim, strings.Repeat("─", p.width))
	if borders > 0 {
		view = view.prepend([]string{border})
	}
	if borders > 1 {
		view.rows = append(view.rows, border)
	}
	return view
}

func (p *painter) inputLayoutWithPrefix(e editor, placeholder string, limit int, prefix string) layout {
	width := max(1, p.width-widthOf(prefix))
	if e.text == "" {
		return layout{
			rows:   []string{p.style(bold, prefix) + p.style(dim, truncate(placeholder, width))},
			cursor: &cursorPosition{column: widthOf(prefix)},
		}
	}
	rows := wrap(e.text, width)
	cursorRow := 0
	for i, row := range rows {
		if row.start <= e.at {
			cursorRow = i
		}
	}
	column := widthOf(e.text[rows[cursorRow].start:e.at])
	if column >= width {
		blank := row{start: e.at, end: e.at}
		rows = append(rows[:cursorRow+1], append([]row{blank}, rows[cursorRow+1:]...)...)
		cursorRow++
		column = 0
	}
	limit = max(1, limit)
	start := min(max(cursorRow-limit+1, 0), max(0, len(rows)-limit))
	end := min(len(rows), start+limit)
	view := layout{cursor: &cursorPosition{row: cursorRow - start, column: widthOf(prefix) + column}}
	view.rows = p.inlineRows(rows[start:end], e.inlineSpans(), width)
	for i, text := range view.rows {
		lead := strings.Repeat(" ", widthOf(prefix))
		if i == 0 {
			lead = p.style(bold, prefix)
		}
		view.rows[i] = lead + text
	}
	return view
}

func (p *painter) promptSpans(text string, images int) []inlineSpan {
	if !p.color {
		return nil
	}
	e := editor{text: text, images: imageMarkers(text, images)}
	e.restoreSkills(p.skillNames)
	return e.inlineSpans()
}

// Wrap plain text first so style escapes never affect column or cursor positions.
func (p *painter) inlineRows(rows []row, spans []inlineSpan, width int) []string {
	lines := make([]string, len(rows))
	for i, line := range rows {
		for len(spans) > 0 && spans[0].end <= line.start {
			spans = spans[1:]
		}
		if widthOf(line.text) > width {
			lines[i] = truncate(line.text, width)
			continue
		}
		lines[i] = p.inlineRow(line, spans, "")
	}
	return lines
}

func (p *painter) inlineRow(line row, spans []inlineSpan, style string) string {
	if !p.color || len(spans) == 0 || spans[0].start >= line.end {
		return p.style(style, line.text)
	}
	var out strings.Builder
	at := 0
	for _, span := range spans {
		if span.start >= line.end {
			break
		}
		start, end := max(at, span.start-line.start), min(line.end, span.end)-line.start
		if start < end {
			out.WriteString(p.style(style, line.text[at:start]))
			out.WriteString(p.style(accent, line.text[start:end]))
			at = end
		}
	}
	out.WriteString(p.style(style, line.text[at:]))
	return out.String()
}
