package tui

import (
	"strings"
	"unicode"

	"github.com/rivo/uniseg"
)

func Clean(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r == '\n' || !unicode.IsControl(r) {
			return r
		}
		return -1
	}, text)
}

func SingleLine(text string) string {
	return strings.Join(strings.Fields(Clean(text)), " ")
}

func Width(text string) int { return uniseg.StringWidth(text) }

func Truncate(text string, width int) string {
	if width <= 0 {
		return ""
	}
	if Width(text) <= width {
		return text
	}
	if width == 1 {
		return "…"
	}
	it := uniseg.NewGraphemes(text)
	var result strings.Builder
	for it.Next() && it.Width() <= width-1 {
		result.WriteString(it.Str())
		width -= it.Width()
	}
	return result.String() + "…"
}

// Row records the half-open byte range of a wrapped line in its source.
type Row struct {
	Text       string
	Start, End int
}

func Wrap(text string, width int) []Row {
	width = max(1, width)
	var rows []Row
	iterator := uniseg.NewGraphemes(text)
	start, cells := 0, 0
	for iterator.Next() {
		from, to := iterator.Positions()
		if iterator.Str() == "\n" {
			rows = append(rows, Row{Text: text[start:from], Start: start, End: from})
			start, cells = to, 0
			continue
		}
		if cells > 0 && cells+iterator.Width() > width {
			rows = append(rows, Row{Text: text[start:from], Start: start, End: from})
			start, cells = from, 0
		}
		cells += iterator.Width()
	}
	return append(rows, Row{Text: text[start:], Start: start, End: len(text)})
}
