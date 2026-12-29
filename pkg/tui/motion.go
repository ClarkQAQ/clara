package tui

import (
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// GraphemeBoundary snaps a byte offset inside a grapheme to the preceding
// (negative direction) or following edge.
func GraphemeBoundary(text string, at, direction int) int {
	it := uniseg.NewGraphemes(text)
	for it.Next() {
		start, end := it.Positions()
		if start < at && at < end {
			if direction < 0 {
				return start
			}
			return end
		}
	}
	return at
}

// MoveGrapheme returns the next or previous grapheme boundary in bytes.
func MoveGrapheme(text string, at, direction int) int {
	iterator := uniseg.NewGraphemes(text)
	for iterator.Next() {
		start, end := iterator.Positions()
		if direction < 0 && end >= at {
			return start
		}
		if direction > 0 && end > at {
			return end
		}
	}
	return at
}

// MoveWord returns the byte offset of the adjacent whitespace-delimited word.
func MoveWord(text string, at, direction int) int {
	if direction < 0 {
		for at > 0 {
			r, size := utf8.DecodeLastRuneInString(text[:at])
			if !unicode.IsSpace(r) {
				break
			}
			at -= size
		}
		for at > 0 {
			r, size := utf8.DecodeLastRuneInString(text[:at])
			if unicode.IsSpace(r) {
				break
			}
			at -= size
		}
	} else {
		for at < len(text) {
			r, size := utf8.DecodeRuneInString(text[at:])
			if unicode.IsSpace(r) {
				break
			}
			at += size
		}
		for at < len(text) {
			r, size := utf8.DecodeRuneInString(text[at:])
			if !unicode.IsSpace(r) {
				break
			}
			at += size
		}
	}
	return at
}

// VerticalMotion remembers the desired display column across short lines.
type VerticalMotion struct {
	column int
	active bool
}

// Reset drops the remembered column after an edit, resize or horizontal move.
func (m *VerticalMotion) Reset() { m.active = false }

// Move advances by wrapped rows and returns the new byte offset.
func (m *VerticalMotion) Move(text string, at, direction, width int) int {
	rows := Wrap(text, max(1, width))
	if last := rows[len(rows)-1]; at == last.End && Width(last.Text) >= width {
		rows = append(rows, Row{Start: at, End: at})
	}
	current := 0
	for i, line := range rows {
		if line.Start <= at {
			current = i
		}
	}
	if !m.active {
		m.column = Width(text[rows[current].Start:at])
		m.active = true
	}
	target := min(max(0, current+direction), len(rows)-1)
	line := rows[target]
	at = line.Start
	column := 0
	it := uniseg.NewGraphemes(line.Text)
	for it.Next() {
		if column+it.Width() > m.column {
			break
		}
		_, end := it.Positions()
		at = line.Start + end
		column += it.Width()
	}
	return at
}
