package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"clara/pkg/tool/fs"
	"clara/pkg/tool/fs/hashline"
)

func anchorHeaderBytes(path fs.Path) int {
	return len(path) + len("[#0000]")
}

func anchorRowBytes(lines []string, index int) int {
	return len(lines[index]) + len(strconv.Itoa(index+1)) + len("\n:")
}

func fitAnchorRows(lines []string, start, end, budget int) (next, used int) {
	next = start
	for next < end {
		size := anchorRowBytes(lines, next)
		if size > budget-used {
			break
		}
		used += size
		next++
	}
	return next, used
}

func (s *Files) anchoredSection(path fs.Path, raw string, lines []string, start, end int) string {
	seen := make([]int, end-start)
	for index := range seen {
		seen[index] = start + index + 1
	}
	snapshot := s.store.Record(path.String(), raw, seen)
	var section strings.Builder
	fmt.Fprintf(&section, "[%s#%s]", path, snapshot.Tag)
	for index := start; index < end; index++ {
		fmt.Fprintf(&section, "\n%d:%s", index+1, lines[index])
	}
	return section.String()
}

func (s *Files) editRecovery(ctx context.Context, anchor *hashline.AnchorError, rows, bytes int) string {
	const header = "\nCurrent snapshot for retry:\n"
	const contextLines = 3
	line, limit := max(1, anchor.Line), max(1, anchor.Limit)
	budget := bytes - len(header) - anchorHeaderBytes(anchor.Path)
	if budget < 0 {
		return anchoredReadHint(anchor.Path, line, limit)
	}
	view, err := s.service.View(ctx, anchor.Path, readLimit)
	if err != nil || view.Entry.IsDir || view.Binary || view.Truncated {
		return anchoredReadHint(anchor.Path, line, limit)
	}
	parsed, err := hashline.ParseText(view.Text)
	if err != nil {
		return anchoredReadHint(anchor.Path, line, limit)
	}
	lines := parsed.Lines
	if len(lines) == 0 {
		const empty = "\n0 lines"
		if budget < len(empty) {
			return anchoredReadHint(anchor.Path, 1, limit)
		}
		return header + s.anchoredSection(anchor.Path, view.Text, lines, 0, 0) + empty
	}
	line = min(line, len(lines))
	start := line - 1
	targetEnd := start + min(limit, len(lines)-start)
	end, used := fitAnchorRows(lines, start, min(targetEnd, start+rows), budget)
	if end == start {
		return anchoredReadHint(anchor.Path, line, limit)
	}
	if end < targetEnd {
		return header + s.anchoredSection(anchor.Path, view.Text, lines, start, end) + anchoredReadHint(anchor.Path, line, limit)
	}
	for start > max(0, line-1-contextLines) && end-start < rows {
		size := anchorRowBytes(lines, start-1)
		if size > budget-used {
			break
		}
		start--
		used += size
	}
	end, _ = fitAnchorRows(lines, end, min(len(lines), end+contextLines, start+rows), budget-used)
	return header + s.anchoredSection(anchor.Path, view.Text, lines, start, end)
}

func anchoredReadHint(path fs.Path, line, limit int) string {
	quoted, _ := json.Marshal(path.String())
	return fmt.Sprintf("\nCall read with {\"path\":%s,\"anchored\":true,\"offset\":%d,\"limit\":%d} before rebuilding the edit.", quoted, line, limit)
}
