package tui

import "strings"

type BoxRow struct {
	Text, Style string
}

type Box struct {
	Title, Help, Error string
	Rows               []BoxRow
	Focus              int
	Cursor             *Cursor
}

func (p *Screen) BoxWidth() int { return max(1, p.Width-4) }

// InfoBox keeps the focused row visible as the terminal shrinks.
func (p *Screen) InfoBox(box Box) Layout {
	h, w := p.ContentHeight(), max(48, Width(box.Title)+3)
	for _, line := range box.Rows {
		w = max(w, Width(line.Text)+1)
	}
	w = min(w, p.BoxWidth())
	frame := p.Width >= 8 && h >= 3
	limit := h
	if frame {
		limit -= 2
	}
	help, style := box.Help, Dim
	if box.Error != "" {
		help, style = box.Error, Red
	}
	footer := help != "" && limit > 1
	if footer {
		limit--
	}
	start := min(max(0, box.Focus-limit+1), max(0, len(box.Rows)-limit))
	var view Layout
	if frame {
		title := Truncate(SingleLine(box.Title), w-1)
		view.Rows = append(view.Rows, p.Style(Dim, "╭─ ")+p.Style(Bold, title)+p.Style(Dim, " "+strings.Repeat("─", w-1-Width(title))+"╮"))
	}
	for i := start; i < min(len(box.Rows), start+limit); i++ {
		line := box.Rows[i]
		text := Truncate(strings.ReplaceAll(Clean(line.Text), "\n", " "), w)
		value := p.Style(line.Style, text)
		if box.Cursor != nil && box.Cursor.Row == i {
			view.Cursor = &Cursor{Row: len(view.Rows), Column: box.Cursor.Column}
			if frame {
				view.Cursor.Column += 2
			}
		}
		if frame {
			value = p.Style(Dim, "│ ") + value + strings.Repeat(" ", max(0, w-Width(text))) + p.Style(Dim, " │")
		}
		view.Rows = append(view.Rows, value)
	}
	if frame {
		view.Rows = append(view.Rows, p.Style(Dim, "╰"+strings.Repeat("─", w+2)+"╯"))
	}
	if footer {
		view.Rows = append(view.Rows, p.Style(style, Truncate(Clean(help), p.Width)))
	}
	return view
}
