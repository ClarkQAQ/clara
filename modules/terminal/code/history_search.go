package terminal

import (
	"strings"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
	"clara/pkg/util/searchtext"
)

type historySearch struct {
	query   editor
	matches []int
}

func historyText(entry session.InputHistoryEntry) string { return entry.Text }

func (a *app) openHistorySearch() {
	if err := a.loadInputHistory(); err != nil {
		a.notice(err)
	}
	a.primed, a.hint = false, ""
	a.picker = &picker{history: &historySearch{matches: searchtext.MatchHistory(a.inputHistory, "", historyText)}}
}

func (a *app) handleHistorySearch(input tui.Key) {
	p := a.picker
	search := p.history
	switch input.Code {
	case "escape", "ctrl-c":
		a.picker = nil
	case "enter":
		if len(search.matches) > 0 {
			a.restoreHistoryEntry(a.inputHistory[search.matches[p.selected]])
			a.historyAt = -1
			a.picker = nil
		}
	case "up":
		p.selected = max(0, p.selected-1)
	case "down":
		p.selected = min(max(0, len(search.matches)-1), p.selected+1)
	case "newline":
		return
	default:
		if input.Code == "paste" {
			input.Text = strings.ReplaceAll(tui.Clean(input.Text), "\n", " ")
		}
		before := search.query.text
		search.query.key(input)
		if search.query.text != before {
			search.matches = searchtext.MatchHistory(a.inputHistory, search.query.text, historyText)
			p.selected = 0
		}
	}
}

func (a *app) historySearchLayout() tui.Layout {
	p, view := a.picker, &a.view
	search := p.history
	pane := view.inputLayout(search.query, "Search input history", 1)
	available := view.ContentHeight() - len(pane.Rows)
	if available <= 0 {
		return pane
	}
	help := a.hints("↑/↓ Select   Enter Recall   Esc Cancel")
	showHelp := help != "" && available > 1
	if showHelp {
		available--
	}
	limit := min(8, available)
	start := min(max(0, p.selected-limit+1), max(0, len(search.matches)-limit))
	for i := start; i < min(len(search.matches), start+limit); i++ {
		entry := a.inputHistory[search.matches[i]]
		label := tui.SingleLine(entry.Text)
		if label == "" && len(entry.Attachments) > 0 {
			label = "Image attachment"
			if name := tui.SingleLine(entry.Attachments[0].Filename); name != "" {
				label += " · " + name
			}
		}
		row := tui.Truncate("  "+label, view.Width)
		if i == p.selected {
			if view.Color {
				row = view.Style(tui.Accent, row)
			} else {
				row = tui.ReverseVideo + row + tui.Reset
			}
		}
		pane.Rows = append(pane.Rows, row)
	}
	if len(search.matches) == 0 {
		message := "  No matching history"
		if len(a.inputHistory) == 0 {
			message = "  No input history"
		}
		pane.Rows = append(pane.Rows, view.Style(tui.Dim, tui.Truncate(message, view.Width)))
	}
	if showHelp {
		pane.Rows = append(pane.Rows, view.Style(tui.Dim, tui.Truncate(help, view.Width)))
	}
	return pane
}
