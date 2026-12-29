package files

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sergi/go-diff/diffmatchpatch"
)

type editMetadata struct {
	Diff             string `json:"diff"`
	Patch            string `json:"patch"`
	FirstChangedLine int    `json:"firstChangedLine"`
}

// Render both the numbered view and a unified patch with four context lines.
func editDetails(path, before, after string) editMetadata {
	const contextLines = 4
	width := len(strconv.Itoa(max(strings.Count(before, "\n"), strings.Count(after, "\n")) + 1))
	var display, patch, hunk strings.Builder
	fmt.Fprintf(&patch, "--- %s\n+++ %s\n", path, path)
	old, next, oldStart, newStart := 1, 1, 1, 1
	first := 0
	flush := func() {
		if hunk.Len() == 0 {
			return
		}
		minus, plus := old-oldStart, next-newStart
		fmt.Fprintf(&patch, "@@ -%d,%d +%d,%d @@\n", oldStart-1+min(minus, 1), minus, newStart-1+min(plus, 1), plus)
		patch.WriteString(hunk.String())
		hunk.Reset()
	}
	chunks := lineDiff(before, after, 0)
	for i, chunk := range chunks {
		lines := strings.SplitAfter(chunk.Text, "\n")
		if lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		for index, line := range lines {
			number := old
			prefix := byte(' ')
			switch chunk.Type {
			case diffmatchpatch.DiffEqual:
				if (i == 0 || index >= contextLines) && (i == len(chunks)-1 || index < len(lines)-contextLines) {
					if hunk.Len() != 0 || index == 0 {
						flush()
						fmt.Fprintf(&display, " %*s ...\n", width, "")
					}
					old++
					next++
					oldStart, newStart = old, next
					continue
				}
			case diffmatchpatch.DiffInsert:
				number, prefix = next, '+'
			case diffmatchpatch.DiffDelete:
				prefix = '-'
			}
			if prefix != ' ' && first == 0 {
				first = next
			}
			if prefix != '+' {
				old++
			}
			if prefix != '-' {
				next++
			}
			fmt.Fprintf(&display, "%c%*d %s\n", prefix, width, number, strings.TrimSuffix(line, "\n"))
			hunk.WriteByte(prefix)
			hunk.WriteString(line)
			if !strings.HasSuffix(line, "\n") {
				hunk.WriteString("\n\\ No newline at end of file\n")
			}
		}
	}
	flush()
	return editMetadata{Diff: strings.TrimSuffix(display.String(), "\n"), Patch: patch.String(), FirstChangedLine: first}
}

func lineDiff(before, after string, timeout time.Duration) []diffmatchpatch.Diff {
	engine := diffmatchpatch.New()
	engine.DiffTimeout = timeout
	left, right, lines := engine.DiffLinesToRunes(before, after)
	return engine.DiffCharsToLines(engine.DiffMainRunes(left, right, false), lines)
}
