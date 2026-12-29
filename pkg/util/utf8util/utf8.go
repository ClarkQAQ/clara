// Package utf8util handles UTF-8 boundaries in byte-oriented previews and streams.
package utf8util

import (
	"strings"
	"unicode/utf8"
)

// Excerpt appends an ellipsis when text exceeds n bytes, omitting incomplete runes.
func Excerpt(text string, n int) string {
	if n < 0 {
		n = 0
	}
	if len(text) <= n {
		return text
	}
	return strings.ToValidUTF8(text[:n], "") + "…"
}

// CompleteEnd returns the length of data excluding an incomplete final rune.
// Invalid bytes are available to the caller immediately.
func CompleteEnd(data []byte) int {
	end := len(data)
	if end == 0 {
		return 0
	}
	start := end - 1
	for start > 0 && end-start < utf8.UTFMax && !utf8.RuneStart(data[start]) {
		start--
	}
	if !utf8.FullRune(data[start:]) {
		return start
	}
	return end
}
