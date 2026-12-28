package terminal

import (
	"strings"
	"time"

	session "clara/internal/store/code"
)

func (a *app) finishThoughts(at time.Time) {
	a.commitSteps(a.thoughts.Pending(at))
	a.thoughts = nil
}

func (p *painter) thoughtRows(cell session.Cell) []string {
	text := cell.Text
	if p.outputsExpanded || text == "" {
		text = cell.ThoughtText(p.home)
	}
	text = strings.TrimSpace(clean(text))
	if text == "" {
		return nil
	}
	indent := "  "
	if p.width < 4 {
		indent = ""
	}
	width := max(1, p.width-len(indent))
	if !p.outputsExpanded {
		more := cell.ThoughtRef != "" && cell.Text != ""
		return p.thoughtPreview(text, indent, width, more)
	}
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

func (p *painter) thoughtPreview(text, indent string, width int, more bool) []string {
	const lines = 2
	var rows []string
	for text != "" && len(rows) < lines {
		var line string
		line, text, _ = strings.Cut(text, "\n")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if p.markdown == nil || *p.markdown {
			var plain strings.Builder
			for _, part := range inlineSpans(line) {
				plain.WriteString(part.text)
			}
			line = plain.String()
		}
		for _, r := range wrap(line, width) {
			rows = append(rows, r.text)
			if len(rows) == lines {
				more = more || r.end < len(line) || text != ""
				break
			}
		}
	}
	for i, row := range rows {
		if more && i == len(rows)-1 {
			row = strings.TrimSpace(row) + "…"
		}
		rows[i] = indent + p.style(dim+"\x1b[3m", truncate(row, width))
	}
	return append(rows, "")
}
