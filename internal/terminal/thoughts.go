package terminal

import (
	"strings"
	"time"

	session "clara/internal/store/code"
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
	text := strings.TrimSpace(clean(cell.ThoughtText(p.home)))
	if text == "" {
		return nil
	}
	indent := "  "
	if p.width < 4 {
		indent = ""
	}
	width := max(1, p.width-len(indent))
	var rows []string
	for line := range strings.SplitSeq(text, "\n") {
		spans := []span{{text: line}}
		if p.markdown == nil || *p.markdown {
			spans = inlineSpans(line)
		}
		for i := range spans {
			spans[i].style = dim + "\x1b[3m" + spans[i].style
		}
		for _, row := range p.spanRows(spans, width) {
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
	line := strings.TrimSpace(clean(text[strings.LastIndexByte(text, '\n')+1:]))
	if p.markdown == nil || *p.markdown {
		var plain strings.Builder
		for _, part := range inlineSpans(line) {
			plain.WriteString(part.text)
		}
		line = plain.String()
	}
	prefix := p.indicator(now) + " "
	if p.width < 4 {
		prefix = ""
	}
	width := p.width - widthOf(prefix)
	if widthOf(hint) > width/2 {
		hint = ""
	}
	width -= widthOf(hint)
	if excess := widthOf(line) - width; excess > 0 {
		// Follow the newest text without splitting a grapheme at the left edge.
		it := uniseg.NewGraphemes(line)
		for excess >= 0 && it.Next() {
			excess -= it.Width()
		}
		_, end := it.Positions()
		line = "…" + line[end:]
	}
	return p.style(dim, prefix) + p.style(dim+"\x1b[3m", line) + p.style(dim, hint)
}
