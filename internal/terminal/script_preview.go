package terminal

import (
	"cmp"
	"strconv"
	"strings"
	"time"

	session "clara/internal/store/code"
)

// Keep the preview to a heading, two source rows and a result.
// The full script and every nested output remain available in the expanded view.
func (p *painter) scriptSourcePreview(code string, width int) []string {
	var rows []string
	inner := max(1, width-2)
	for line := range strings.SplitSeq(strings.TrimSpace(code), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if len(rows) == 2 {
			rows[1] = truncate(rows[1]+"…", inner)
			break
		}
		rows = append(rows, truncate(line, inner))
	}
	if len(rows) == 0 {
		return nil
	}
	return p.appendCodeRows(nil, strings.Join(rows, "\n"), width)
}

func (p *painter) scriptHeading(parent session.ToolActivity, count, width int, now time.Time) []string {
	status := toolStatus(parent, now, true)
	color := toolColor(parent)
	for _, label := range []string{stepCount(count, "call"), strconv.Itoa(count)} {
		heading := []span{{"┌ ", dim}, {scriptTitle, bold + color}, {" · " + label, dim}}
		rows := p.spanRows(append(heading, status...), width)
		if p.outputsExpanded || len(rows) == 1 {
			return rows
		}
	}
	title := scriptTitle
	if parent.Status == "failed" {
		title = "failed"
	}
	text := strings.TrimSpace(title + " " + toolTime(parent, now))
	return []string{p.style(color, truncate(text, width))}
}

func (p *painter) scriptResultPreview(parent session.ToolActivity, calls []session.ToolActivity) (string, string) {
	if failure := cmp.Or(parent.OutputSaveError, parent.DetailSaveError, parent.Error); failure != "" {
		return singleLine(failure), red
	}
	if parent.OutputIncomplete {
		return "Output may be incomplete.", dim
	}
	preview := p.previewLines == nil || *p.previewLines > 0
	var live string
	for _, c := range calls {
		failure := cmp.Or(c.OutputSaveError, c.DetailSaveError, c.Error)
		switch {
		case c.Status == "failed":
			failure = cmp.Or(failure, c.Status)
		case c.OutputIncomplete || c.Status == "cancelled":
			return singleLine(c.Name + " · " + cmp.Or(failure, "incomplete")), dim
		}
		if failure != "" {
			failure = strings.TrimSpace(strings.TrimPrefix(failure, c.Name+":"))
			return singleLine(c.Name + " · " + failure), red
		}
		if preview && parent.Active() && c.Name == "bash" && c.Output != "" && (live == "" || c.Active()) {
			live = strings.TrimSpace(c.Output)
		}
	}
	if live != "" {
		return clean(live[strings.LastIndexByte(live, '\n')+1:]), dim
	}
	if !preview {
		return "", dim
	}
	first, _, more := strings.Cut(strings.TrimSpace(parent.Output), "\n")
	if more || parent.Omitted > 0 || parent.ResultBytes > int64(len(parent.Output)) {
		first += "…"
	}
	return clean(first), dim
}
