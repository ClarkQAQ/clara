package terminal

import (
	"cmp"
	"strings"

	session "clara/internal/store/code"
)

// Cache the formatted source separately from the changing count and elapsed time.
func (p *painter) scriptSourceRows(code string, width int) []string {
	var lines []string
	if p.outputsExpanded {
		lines = strings.Split(code, "\n")
	} else {
		room := width - widthOf(scriptTitle) - 1
		if room < 2 {
			return []string{p.style(bold, truncate(scriptTitle, width))}
		}
		lines = scriptPreviewLines(code, room, width)
	}
	heading := []span{{scriptTitle, bold}, {"(", dim}}
	var rows []string
	for i, line := range lines {
		heading = append(heading, span{line, accent})
		if i == len(lines)-1 {
			heading = append(heading, span{")", dim})
		}
		rows = append(rows, p.spanRows(heading, width)...)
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
			lines[1] = truncate(lines[1]+"…", width-1)
			break
		}
		if len(lines) == 0 {
			// Leave room for ')' if the script fits on a single row.
			line = truncate(line, first+width)
			if end := wrap(line, first-1)[0].end; end < len(line) {
				lines = append(lines, line[:end])
				line = line[end:]
			}
		}
		lines = append(lines, truncate(line, width-1))
	}
	if len(lines) == 0 {
		return []string{""}
	}
	return lines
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
