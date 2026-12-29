package tui

import (
	"regexp"
	"strings"

	"github.com/rivo/uniseg"
)

type Span struct{ Text, Style string }

var ansiStyle = regexp.MustCompile(`\x1b\[[0-9;]*m`)
var listMarker = regexp.MustCompile(`^( *)([-+*]|[0-9]+[.)]) `)

var inlineMarkdown = regexp.MustCompile("(`[^`\n]+`|\\*\\*[^*\n]+\\*\\*|\\*[^*\n]+\\*|\\[[^]\\n]+\\]\\([^ )\\n]+\\))")

func InlineSpans(text string) []Span {
	var spans []Span
	at := 0
	for _, match := range inlineMarkdown.FindAllStringIndex(text, -1) {
		spans = append(spans, Span{Text: text[at:match[0]]})
		part := text[match[0]:match[1]]
		switch {
		case strings.HasPrefix(part, "`"):
			spans = append(spans, Span{Text: part[1 : len(part)-1], Style: Accent})
		case strings.HasPrefix(part, "**"):
			spans = append(spans, Span{Text: part[2 : len(part)-2], Style: Bold})
		case strings.HasPrefix(part, "*"):
			spans = append(spans, Span{Text: part[1 : len(part)-1], Style: "\x1b[3m"})
		case strings.HasPrefix(part, "["):
			end := strings.Index(part, "](")
			spans = append(spans, Span{Text: part[1:end], Style: Accent + "\x1b[4m"}, Span{Text: " (" + part[end+2:len(part)-1] + ")", Style: Dim})
		}
		at = match[1]
	}
	return append(spans, Span{Text: text[at:]})
}

func (p *Screen) SpanRows(spans []Span, width int) []string {
	width = max(1, width)
	var rows []string
	var line strings.Builder
	cells := 0
	for _, item := range spans {
		var segment strings.Builder
		flush := func() {
			line.WriteString(p.Style(item.Style, segment.String()))
			segment.Reset()
		}
		it := uniseg.NewGraphemes(item.Text)
		for it.Next() {
			if cells > 0 && cells+it.Width() > width {
				flush()
				rows = append(rows, line.String())
				line.Reset()
				cells = 0
			}
			if it.Width() > width {
				segment.WriteString("…")
				cells++
				continue
			}
			segment.WriteString(it.Str())
			cells += it.Width()
		}
		flush()
	}
	return append(rows, line.String())
}

func (p *Screen) Markdown(text string, width int) []string {
	return p.MarkdownWithSyntax(text, width, false)
}

func startsFence(line string) bool {
	return strings.HasPrefix(line, "~~~") || strings.HasPrefix(line, "```")
}

func headingLevel(line string) int {
	text := strings.TrimLeft(line, "#")
	if !strings.HasPrefix(text, " ") {
		return 0
	}
	return len(line) - len(text)
}

func (p *Screen) appendCodeRows(rows []string, text string, width int) []string {
	prefix := ""
	if width >= 3 {
		prefix = "│ "
	}
	for _, line := range Wrap(text, max(1, width-2)) {
		rows = append(rows, p.Style(Dim, prefix)+p.Style(Accent, Truncate(line.Text, width-Width(prefix))))
	}
	return rows
}

func (p *Screen) MarkdownWithSyntax(text string, width int, keepSyntax bool) []string {
	var rows []string
	var fence string
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trim := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trim, fence) && strings.Trim(trim, fence[:1]) == "" {
				fence = ""
				rows = append(rows, p.Style(Dim, Truncate("└", width)))
				continue
			}
			rows = p.appendCodeRows(rows, line, width)
			continue
		}
		if startsFence(trim) {
			info := strings.TrimLeft(trim, trim[:1])
			fence = trim[:len(trim)-len(info)]
			language := strings.TrimSpace(info)
			if language == "" {
				language = "code"
			}
			rows = append(rows, p.Style(Dim, Truncate("┌ "+language, width)))
			continue
		}
		if level := headingLevel(trim); level > 0 {
			style := Bold
			if level == 1 {
				style += "\x1b[4m"
			}
			if !keepSyntax {
				trim = strings.TrimSpace(trim[level:])
			}
			rows = append(rows, p.SpanRows([]Span{{Text: trim, Style: style}}, width)...)
			continue
		}
		if table, n := p.markdownTable(lines[i:], width); n > 0 {
			rows = append(rows, table...)
			i += n - 1
			continue
		}
		rows = append(rows, p.markdownLine(line, width, keepSyntax)...)
	}
	return rows
}

func (p *Screen) markdownLine(line string, width int, keepSyntax bool) []string {
	var prefix, continuation string
	if quote, ok := strings.CutPrefix(strings.TrimLeft(line, " "), "> "); ok {
		prefix, continuation, line = "│ ", "│ ", quote
	} else if marker := listMarker.FindStringSubmatch(line); marker != nil {
		prefix, line = marker[0], line[len(marker[0]):]
		if !keepSyntax && len(marker[2]) == 1 {
			prefix = marker[1] + "• "
			switch {
			case strings.HasPrefix(line, "[ ] "):
				prefix, line = marker[1]+"☐ ", line[4:]
			case strings.HasPrefix(line, "[x] "), strings.HasPrefix(line, "[X] "):
				prefix, line = marker[1]+"☑ ", line[4:]
			}
		}
		continuation = strings.Repeat(" ", Width(prefix))
	}
	space := width - Width(prefix)
	if prefix == "" || space < 2 {
		return p.SpanRows(InlineSpans(prefix+line), width)
	}
	rows := p.SpanRows(InlineSpans(line), space)
	for i, row := range rows {
		rows[i] = prefix + row
		prefix = continuation
	}
	return rows
}

func StripStyles(text string) string {
	return ansiStyle.ReplaceAllString(text, "")
}
