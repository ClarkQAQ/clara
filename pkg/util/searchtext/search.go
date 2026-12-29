// Package searchtext normalizes Unicode text and tokenizes it for indexing and search.
package searchtext

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

type CJKMode uint8

const (
	CJKPairs CJKMode = iota
	CJKIsolated
	CJKAll
)

func Normalize(value string) string {
	return strings.Join(strings.Fields(strings.ToLower(norm.NFKC.String(value))), " ")
}

func IsCJK(value rune) bool {
	return unicode.In(value, unicode.Han, unicode.Hiragana, unicode.Katakana)
}

// Visit emits words and adjacent CJK character pairs from normalized text.
func Visit(text string, mode CJKMode, emit func(string)) {
	const maxWordRunes = 29
	var start, wordRunes int
	var previous rune
	flush := func(end int) {
		if wordRunes > 0 {
			emit(text[start:end])
			wordRunes = 0
		}
	}
	for pos, char := range text {
		switch {
		case IsCJK(char):
			flush(pos)
			if IsCJK(previous) {
				emit(string([]rune{previous, char}))
			}
			if mode == CJKAll || mode == CJKIsolated && !IsCJK(previous) && !startsCJK(text[pos+utf8.RuneLen(char):]) {
				emit(string(char))
			}
		case unicode.IsLetter(char) || unicode.IsNumber(char) || unicode.IsMark(char):
			if wordRunes == maxWordRunes {
				flush(pos)
			}
			if wordRunes == 0 {
				start = pos
			}
			wordRunes++
		default:
			flush(pos)
		}
		previous = char
	}
	flush(len(text))
}

func startsCJK(text string) bool {
	char, _ := utf8.DecodeRuneInString(text)
	return IsCJK(char)
}
