package session

import (
	"context"
	"strings"
)

const ProposedPlanKind = "proposed_plan"

type planningKey struct{}

// WithPlanning marks a terminal run's display records without changing model history.
func WithPlanning(ctx context.Context) context.Context {
	return context.WithValue(ctx, planningKey{}, true)
}

func planReply(text string) (string, *string) {
	if document := CompletePlan(text); document != "" {
		return document, nil
	}
	if strings.TrimSpace(text) == "" {
		return "", new("")
	}
	return "", new(text)
}

// CompletePlan returns the source of a single complete, nonempty proposal.
func CompletePlan(text string) string {
	for _, cell := range PlanCells(text, false) {
		if cell.Kind == ProposedPlanKind {
			return cell.Text
		}
	}
	return ""
}

// PlanCells separates a single standalone proposal from the surrounding reply.
// Streaming previews an open block and holds back a possible split tag.
func PlanCells(text string, streaming bool) []Cell {
	const open, close = "<proposed_plan>", "</proposed_plan>"
	plain := func() []Cell {
		if strings.TrimSpace(text) == "" {
			return nil
		}
		return []Cell{{Kind: "assistant", Text: strings.Trim(text, "\r\n")}}
	}
	start, body, end, after := -1, 0, -1, 0
	var offset, depth int
	var fence string
	for raw := range strings.Lines(text) {
		at := offset
		offset += len(raw)
		line := strings.TrimLeft(raw, " ")
		if len(raw)-len(line) > 3 || strings.HasPrefix(line, "\t") {
			continue
		}
		tag := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(tag, fence) {
				if strings.Trim(tag, fence[:1]) == "" {
					depth--
					if depth == 0 {
						fence = ""
					}
				} else if start >= 0 && end < 0 {
					// A Markdown sample in a plan can contain its own fenced commands.
					depth++
				}
			}
			continue
		}
		if strings.HasPrefix(tag, "```") || strings.HasPrefix(tag, "~~~") {
			fence = tag[:len(tag)-len(strings.TrimLeft(tag, tag[:1]))]
			depth = 1
			continue
		}
		expected := open
		if start >= 0 {
			expected = close
		}
		if streaming && offset == len(text) && !strings.HasSuffix(raw, "\n") && strings.HasPrefix(expected, tag) {
			text = text[:at]
			break
		}
		switch tag {
		case open:
			if start >= 0 {
				return plain()
			}
			start, body = at, offset
		case close:
			if start < 0 || end >= 0 || strings.TrimSpace(text[body:at]) == "" {
				return plain()
			}
			end, after = at, offset
		}
	}
	if start < 0 || end < 0 && !streaming {
		return plain()
	}
	if end < 0 {
		end, after = len(text), len(text)
	}
	var cells []Cell
	appendCell := func(kind, text string) {
		if strings.TrimSpace(text) != "" {
			cells = append(cells, Cell{Kind: kind, Text: strings.Trim(text, "\r\n")})
		}
	}
	appendCell("assistant", text[:start])
	appendCell(ProposedPlanKind, text[body:end])
	appendCell("assistant", text[after:])
	return cells
}
