package tui

import (
	"regexp"
	"strings"
)

var tableDivider = regexp.MustCompile("^:?-+:?$")

const tableGap = " │ "

func tableCells(line string) []string {
	if !strings.Contains(line, "|") || strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
		return nil
	}
	line = strings.TrimSpace(line)
	if startsFence(line) || headingLevel(line) > 0 || strings.HasPrefix(line, "> ") {
		return nil
	}
	var cells []string
	var cell strings.Builder
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && i+1 < len(line) && (line[i+1] == '|' || line[i+1] == '\\'):
			i++
			cell.WriteByte(line[i])
		case line[i] == '|':
			if i > 0 {
				cells = append(cells, strings.TrimSpace(cell.String()))
				cell.Reset()
			}
		default:
			cell.WriteByte(line[i])
		}
	}
	if len(cells) == 0 && !strings.HasPrefix(line, "|") {
		return nil
	}
	if cell.Len() > 0 {
		cells = append(cells, strings.TrimSpace(cell.String()))
	}
	return cells
}

func (p *Screen) markdownTable(lines []string, width int) ([]string, int) {
	if len(lines) < 2 || !strings.Contains(lines[0], "|") || !strings.Contains(lines[1], "|") {
		return nil, 0
	}
	dividers := tableCells(lines[1])
	for _, divider := range dividers {
		if !tableDivider.MatchString(divider) {
			return nil, 0
		}
	}
	header := tableCells(lines[0])
	n := len(header)
	if n == 0 || n != len(dividers) {
		return nil, 0
	}

	// Keep already printed columns stable as later rows arrive.
	columnWidth := (width - (n-1)*Width(tableGap)) / n
	const minColumnWidth = 8 // Four full-width characters before switching to labeled fields.
	stacked := columnWidth < minColumnWidth
	var rows []string
	if !stacked {
		rows = p.tableRow(header, dividers, columnWidth, true)
		rule := strings.Repeat("─", columnWidth)
		rows = append(rows, p.Style(Dim, rule+strings.Repeat("─┼─"+rule, n-1)))
	}
	i := 2
	for ; i < len(lines); i++ {
		cells := tableCells(lines[i])
		if len(cells) == 0 || len(cells) > n {
			break
		}
		for len(cells) < n {
			cells = append(cells, "")
		}
		if !stacked {
			rows = append(rows, p.tableRow(cells, dividers, columnWidth, false)...)
			continue
		}
		if i > 2 {
			rows = append(rows, "")
		}
		for j, cell := range cells {
			field := append(InlineSpans(header[j]), Span{Text: ": ", Style: Dim})
			rows = append(rows, p.SpanRows(append(field, InlineSpans(cell)...), width)...)
		}
	}
	if stacked && i == 2 {
		rows = p.SpanRows(InlineSpans(strings.Join(header, tableGap)), width)
	}
	return rows, i
}

func (p *Screen) tableRow(cells, dividers []string, width int, header bool) []string {
	columns := make([][]string, len(cells))
	height := 0
	for i, cell := range cells {
		columns[i] = p.SpanRows(InlineSpans(cell), width)
		height = max(height, len(columns[i]))
	}
	rows := make([]string, height)
	for y := range rows {
		var row strings.Builder
		for x, column := range columns {
			if x != 0 {
				row.WriteString(p.Style(Dim, tableGap))
			}
			var value string
			if y < len(column) {
				value = column[y]
			}
			padding := max(0, width-Width(StripStyles(value)))
			left := 0
			if value != "" && strings.HasSuffix(dividers[x], ":") {
				left = padding
				if strings.HasPrefix(dividers[x], ":") {
					left /= 2
				}
			}
			if header {
				value = p.Style(Bold, value)
			}
			row.WriteString(strings.Repeat(" ", left))
			row.WriteString(value)
			if x < len(columns)-1 {
				row.WriteString(strings.Repeat(" ", padding-left))
			}
		}
		rows[y] = row.String()
	}
	return rows
}
