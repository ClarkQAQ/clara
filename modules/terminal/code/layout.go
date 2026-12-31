package terminal

import (
	"strings"

	"clara/pkg/tui"
)

func inputPrefix(width int) string {
	if width < 4 {
		return ""
	}
	return "❯ "
}

func (p *painter) inputLayout(e editor, placeholder string, limit int) tui.Layout {
	return p.inputLayoutWithPrefix(e, placeholder, limit, inputPrefix(p.Width))
}

func (p *painter) inputBox(e editor, placeholder, suffix string, limit, borders int) tui.Layout {
	if suffix != "" {
		placeholder = ""
	}
	view := p.inputLayout(e, placeholder, limit)
	if suffix != "" {
		// Wrap after the real cursor. A wide first glyph may need the next
		// row, but must not move the cursor away from the typed prefix.
		indent := tui.Width(inputPrefix(p.Width))
		width := max(1, p.Width-indent)
		used := view.Cursor.Column - indent
		lines := tui.Wrap(strings.Repeat(" ", used)+suffix, width)
		view.Rows[view.Cursor.Row] += p.Style(tui.Dim, tui.Truncate(lines[0].Text[used:], width-used))
		for _, line := range lines[1:] {
			if len(view.Rows) >= limit {
				break
			}
			view.Rows = append(view.Rows, strings.Repeat(" ", indent)+p.Style(tui.Dim, tui.Truncate(line.Text, width)))
		}
	}
	border := p.Style(tui.Dim, strings.Repeat("─", p.Width))
	if borders > 0 {
		view = view.Prepend([]string{border})
	}
	if borders > 1 {
		view.Rows = append(view.Rows, border)
	}
	return view
}

func (p *painter) inputLayoutWithPrefix(e editor, placeholder string, limit int, prefix string) tui.Layout {
	width := max(1, p.Width-tui.Width(prefix))
	if e.text == "" {
		return tui.Layout{
			Rows:   []string{p.Style(tui.Bold, prefix) + p.Style(tui.Dim, tui.Truncate(placeholder, width))},
			Cursor: &tui.Cursor{Column: tui.Width(prefix)},
		}
	}
	rows, cursor := tui.InputRows(e.text, e.at, width, limit)
	cursor.Column += tui.Width(prefix)
	view := tui.Layout{Cursor: &cursor, Rows: p.HighlightRows(rows, e.inlineSpans(), width)}
	for i, text := range view.Rows {
		lead := strings.Repeat(" ", tui.Width(prefix))
		if i == 0 {
			lead = p.Style(tui.Bold, prefix)
		}
		view.Rows[i] = lead + text
	}
	return view
}

func (p *painter) promptSpans(text string, images int) []tui.Range {
	if !p.Color {
		return nil
	}
	e := editor{text: text, images: imageMarkers(text, images)}
	e.restoreSkills(p.skillNames)
	return e.inlineSpans()
}
