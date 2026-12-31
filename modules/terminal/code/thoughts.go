package terminal

import (
	"strings"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
	"github.com/rivo/uniseg"
)

func (a *app) finishThoughts(at time.Time) {
	a.commitSteps(a.thoughts.Pending(at))
	a.thoughts = nil
	a.activity.thinking = false
}

func (p *painter) hiddenThought(cell session.Cell) bool {
	return cell.Kind == session.ThoughtKind && !p.outputsExpanded
}

func (p *painter) thoughtRows(cell session.Cell) []string {
	text := strings.TrimSpace(tui.Clean(cell.ThoughtText(p.home)))
	if text == "" {
		return nil
	}
	indent := "  "
	if p.Width < 4 {
		indent = ""
	}
	width := max(1, p.Width-len(indent))
	var rows []string
	for line := range strings.SplitSeq(text, "\n") {
		spans := []tui.Span{{Text: line}}
		if p.markdown == nil || *p.markdown {
			spans = tui.InlineSpans(line)
		}
		for i := range spans {
			spans[i].Style = tui.Dim + "\x1b[3m" + spans[i].Style
		}
		for _, row := range p.SpanRows(spans, width) {
			if row != "" {
				row = indent + row
			}
			rows = append(rows, row)
		}
	}
	return append(rows, "")
}

func (p *painter) thoughtPreview(text string, now time.Time, hint string) string {
	text = strings.TrimSpace(text)
	line := strings.TrimSpace(tui.Clean(text[strings.LastIndexByte(text, '\n')+1:]))
	if p.markdown == nil || *p.markdown {
		var plain strings.Builder
		for _, part := range tui.InlineSpans(line) {
			plain.WriteString(part.Text)
		}
		line = plain.String()
	}
	prefix := p.indicator(now) + " "
	if p.Width < 4 {
		prefix = ""
	}
	width := p.Width - tui.Width(prefix)
	if tui.Width(hint) > width/2 {
		hint = ""
	}
	width -= tui.Width(hint)
	if excess := tui.Width(line) - width; excess > 0 {
		// Follow the newest text without splitting a grapheme at the left edge.
		it := uniseg.NewGraphemes(line)
		for excess >= 0 && it.Next() {
			excess -= it.Width()
		}
		_, end := it.Positions()
		line = "…" + line[end:]
	}
	return p.Style(tui.Dim, prefix) + p.Style(tui.Dim+"\x1b[3m", line) + p.Style(tui.Dim, hint)
}
