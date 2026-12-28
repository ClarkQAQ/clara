package code

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

const (
	ContextCompactedKind   = "context.compacted"
	ThoughtKind            = "thought"
	ChecklistKind          = "plan.updated"
	maxDisplayCells        = 4096
	maxDisplayBytes        = 1 << 20
	displayTruncatedSuffix = "\n[Display truncated. Full messages remain in session context.]"
)

type Compaction struct {
	DurationMS *int64 `json:",omitempty"`
}

func (c Compaction) clone() Compaction {
	if c.DurationMS != nil {
		c.DurationMS = new(*c.DurationMS)
	}
	return c
}

func (c Cell) DisplayBytes() int {
	size := len(c.Text)
	if c.Tool != nil {
		size += c.Tool.DisplayBytes()
	}
	if c.Checklist != nil {
		size += len(c.Checklist.Explanation)
		for _, step := range c.Checklist.Steps {
			size += len(step.Step) + len(step.Status)
		}
	}
	return size
}

// ParseChecklist ignores unusable snapshots and repeated steps from outcome-only updates.
func ParseChecklist(data []byte, previous *tool.PlanState) *tool.PlanState {
	var state tool.PlanState
	if json.Unmarshal(data, &state) != nil || len(state.Steps) == 0 {
		return nil
	}
	if previous != nil && slices.Equal(previous.Steps, state.Steps) {
		return nil
	}
	for _, step := range state.Steps {
		if strings.TrimSpace(step.Step) == "" {
			return nil
		}
		switch step.Status {
		case "pending", "in_progress", "completed":
		default:
			return nil
		}
	}
	return &state
}

func (t *Turn) appendChecklist(data []byte) {
	var previous *tool.PlanState
	for _, cell := range slices.Backward(t.Cells) {
		if cell.Checklist != nil {
			previous = cell.Checklist
			break
		}
	}
	checklist := ParseChecklist(data, previous)
	if checklist == nil {
		return
	}
	cell := Cell{Kind: ChecklistKind, Checklist: checklist}
	size := cell.DisplayBytes()
	if len(t.Cells) >= maxDisplayCells || t.Bytes+size > maxDisplayBytes {
		t.markTruncated()
		return
	}
	t.Cells = append(t.Cells, cell)
	t.Bytes += size
}

func Text(message model.Message) string {
	var out strings.Builder
	for _, part := range message.Content {
		if text, ok := model.AsMessagePart[model.TextPart](part); ok {
			out.WriteString(text.Text)
		}
	}
	return out.String()
}

func (t *Turn) collect(events []core.Event) string {
	return t.collectStored(events, nil)
}

func (t *Turn) collectStored(events []core.Event, store *Store) string {
	// The replay window may have lost the first deltas or an entire block.
	recovered := store != nil && !t.Staged && len(store.observedThoughts) != 0 &&
		(len(events) > 0 && events[0].Sequence > t.Cursor+1 || slices.ContainsFunc(events, func(e core.Event) bool {
			return e.Sequence > t.Cursor && e.Truncated && strings.HasPrefix(e.Kind, "reasoning_")
		}))
	if recovered {
		t.Thoughts = store.observedThoughts.Clone()
		for _, cell := range store.pendingThoughts {
			t.appendThought(cell, store)
		}
	} else {
		t.Thoughts = t.Thoughts.Clone()
	}
	var interrupted string
	var partial strings.Builder
	partial.WriteString(t.Partial)
	for _, event := range events {
		if event.Sequence <= t.Cursor || (event.RunID != t.ID && event.RunID != "") {
			continue
		}
		t.Cursor = event.Sequence
		if !t.Staged && (event.Kind == "run.cancelled" || event.Kind == "run.failed") {
			interrupted = t.StreamedText + partial.String()
		}
		switch event.Kind {
		case "run.cancelled", "run.failed", "run.completed", "step.completed":
			for _, cell := range t.Thoughts.Pending(event.At) {
				t.appendThought(cell, store)
			}
			t.Thoughts = nil
		}
		switch event.Kind {
		case "team", "runtime":
			t.append(event.Kind, string(event.Data))
		case ChecklistKind:
			t.appendChecklist(event.Data)
		case "run.started":
			t.StartedAt = event.At
		case "run.completed":
			t.FinishedAt, t.Status = event.At, "completed"
		case ContextCompactedKind:
			var compaction Compaction
			if json.Unmarshal(event.Data, &compaction) != nil {
				compaction = Compaction{}
			}
			if cell := t.append(ContextCompactedKind, "Context compacted"); cell != nil {
				cell.Compaction = &compaction
			}
		case "model.started":
			if !recovered {
				t.Thoughts = nil
			}
		case "reasoning_start", "reasoning_delta", "reasoning_end":
			var part model.StreamPart
			if !t.Staged && !recovered && json.Unmarshal(event.Data, &part) == nil {
				t.appendThought(t.Thoughts.Observe(event, part), store)
			}
		case "text_delta":
			var part model.StreamPart
			if !t.Staged && partial.Len() < 256<<10 && json.Unmarshal(event.Data, &part) == nil {
				partial.WriteString(excerpt(part.Delta, (256<<10)-partial.Len()))
			}
		case "text_end":
			if !t.Planning && !t.Staged && partial.Len() > 0 {
				if t.append("assistant", partial.String()) != nil {
					t.StreamedCells = append(t.StreamedCells, len(t.Cells)-1)
				}
				t.StreamedText += partial.String()
				partial.Reset()
			}
		case "model.stream_reset":
			partial.Reset()
			t.discardStreamedCells()
		case "step.completed":
			if t.Planning {
				t.PlanDocument, t.PlanCandidate = "", new("")
				var response model.Response
				if json.Unmarshal(event.Data, &response) == nil && response.FinishReason == model.FinishReasonStop {
					var text strings.Builder
					for _, part := range response.Content {
						if value, ok := model.AsContentType[model.TextContent](part); ok {
							text.WriteString(value.Text)
						}
					}
					t.PlanDocument, t.PlanCandidate = planReply(text.String())
				}
			}
			partial.Reset()
			t.StreamedText = ""
			t.StreamedCells = nil
		case "tool.activity":
			var activity ToolActivity
			if json.Unmarshal(event.Data, &activity) == nil {
				t.upsertTool(activity, store)
			}
		case "tool.result":
			var result model.ToolResultContent
			if json.Unmarshal(event.Data, &result) == nil && tool.IsQuestion(result.ToolName) {
				cell := ToolOutput(result)
				t.append(cell.Kind, cell.Text)
			}
		case "model.error":
			var failure Failure
			if json.Unmarshal(event.Data, &failure) == nil {
				t.Failure = &failure
			}
		case "input.steering", "input.follow":
			var input string
			if json.Unmarshal(event.Data, &input) == nil {
				t.append("user", input)
			}
		case "run.cancelled":
			t.FinishedAt, t.Status = event.At, "cancelled"
			t.PlanCandidate = nil
			t.appendAssistant(partial.String())
			partial.Reset()
			if t.Failure != nil && t.Failure.Kind == "timeout" {
				t.finishTools("failed", event.At)
				t.append("error", t.Failure.Kind+" · "+t.Failure.Message)
			} else {
				t.finishTools("cancelled", event.At)
				t.append("notice", "Interrupted")
			}
		case "run.failed":
			t.FinishedAt, t.Status = event.At, "failed"
			t.PlanCandidate = nil
			t.finishTools("failed", event.At)
			t.appendAssistant(partial.String())
			partial.Reset()
			var failure struct{ Error string }
			if json.Unmarshal(event.Data, &failure) == nil {
				if t.Failure != nil {
					t.append("error", t.Failure.Kind+" · "+t.Failure.Message)
				} else {
					t.append("error", failure.Error)
				}
			}
		}
	}
	t.Partial = partial.String()
	return interrupted
}

func (t *Turn) discardStreamedCells() {
	t.Thoughts = nil
	kept := t.Cells[:0]
	for i, cell := range t.Cells {
		if len(t.StreamedCells) > 0 && i == t.StreamedCells[0] {
			t.StreamedCells = t.StreamedCells[1:]
			if cell.Kind == "assistant" || cell.Kind == ThoughtKind {
				t.Bytes -= len(cell.Text)
				continue
			}
		}
		kept = append(kept, cell)
	}
	clear(t.Cells[len(kept):])
	t.Cells = kept
	t.StreamedCells = nil
	t.StreamedText = ""
}

func ToolOutput(result model.ToolResultContent) Cell {
	if failure, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result.Result); ok {
		detail := result.ToolName + " failed"
		if failure.Error != nil {
			detail += " · " + excerpt(failure.Error.Error(), 500)
		}
		return Cell{Kind: "notice", Text: detail}
	}
	if tool.IsQuestion(result.ToolName) {
		if text, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Result); ok {
			var value struct {
				Questions map[string]string
				Answers   map[string]struct {
					Answers []string
					Notes   string
				}
			}
			if json.Unmarshal([]byte(text.Text), &value) == nil {
				if value.Answers == nil {
					return Cell{}
				}
				keys := make([]string, 0, len(value.Answers))
				for key := range value.Answers {
					keys = append(keys, key)
				}
				slices.Sort(keys)
				lines := []string{"Answered questions"}
				for _, key := range keys {
					answer := value.Answers[key]
					question := key
					if value.Questions[key] != "" {
						question = value.Questions[key]
					}
					line := question + " · " + strings.Join(answer.Answers, ", ")
					if answer.Notes != "" {
						line += " · " + answer.Notes
					}
					lines = append(lines, line)
				}
				return Cell{Kind: "activity", Text: strings.Join(lines, "\n")}
			}
		}
	}
	if result.ToolName == "bash" || result.ToolName == "exec_command" || result.ToolName == "write_stdin" || result.ToolName == "edit" || result.ToolName == "write" || result.ToolName == "remove" || result.ToolName == "move" || result.ToolName == "copy" {
		if text, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Result); ok {
			lines := strings.SplitN(excerpt(strings.TrimSpace(text.Text), 1200), "\n", 9)
			if len(lines) == 9 {
				lines[8] = "…"
			}
			return Cell{Kind: "activity", Text: strings.Join(lines, "\n")}
		}
	}
	return Cell{}
}

func (t *Turn) appendAssistant(text string) {
	if t.Planning {
		for _, cell := range PlanCells(text, false) {
			t.append(cell.Kind, cell.Text)
		}
	} else {
		t.append("assistant", text)
	}
}

func (t *Turn) markTruncated() {
	const note = "[Display history truncated. Full messages remain in session context.]"
	if len(t.Cells) == 0 || t.Cells[len(t.Cells)-1].Text != note {
		t.Cells = append(t.Cells, Cell{Kind: "notice", Text: note})
	}
}

func (t *Turn) append(kind, text string) *Cell {
	room := maxDisplayBytes - t.Bytes
	if text == "" {
		return nil
	}
	if len(t.Cells) >= maxDisplayCells || room <= 0 {
		t.markTruncated()
		return nil
	}
	limit := 16 << 10
	if kind == "assistant" || kind == "user" || kind == ProposedPlanKind {
		limit = 256 << 10
	}
	limit = min(room, limit)
	if len(text) > limit {
		if limit > len(displayTruncatedSuffix) {
			text = excerpt(text, limit-len(displayTruncatedSuffix)) + displayTruncatedSuffix
		} else {
			text = excerpt(text, limit)
		}
	}
	t.Cells = append(t.Cells, Cell{Kind: kind, Text: text})
	t.Bytes += len(text)
	return &t.Cells[len(t.Cells)-1]
}

func excerpt(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && text[limit]&0xc0 == 0x80 {
		limit--
	}
	return text[:limit]
}

func (t *Turn) upsertTool(activity ToolActivity, store *Store) {
	if activity.CallID == "" {
		return
	}
	for i, cell := range t.Cells {
		if cell.Tool != nil && cell.Tool.Key() == activity.Key() {
			budget := max(512, maxDisplayBytes-t.Bytes+cell.Tool.DisplayBytes())
			activity = store.boundedTool(activity, budget)
			t.Bytes += activity.DisplayBytes() - cell.Tool.DisplayBytes()
			t.Cells[i].Tool = &activity
			return
		}
	}
	// Keep the call identity and output reference independently of display previews.
	activity = store.boundedTool(activity, max(512, maxDisplayBytes-t.Bytes))
	t.Cells = append(t.Cells, Cell{Kind: "tool", Tool: &activity})
	t.Bytes += activity.DisplayBytes()
}

func (t *Turn) finishTools(status string, at time.Time) {
	for i, cell := range t.Cells {
		if cell.Tool == nil || !cell.Tool.Active() {
			continue
		}
		activity := *cell.Tool
		activity.Status = status
		activity.OutputIncomplete = activity.Name == "bash"
		activity.Finished = at
		activity.DurationMS = max(0, at.Sub(activity.Started).Milliseconds())
		if activity.Error == "" {
			activity.Error = "Interrupted before a result was recorded"
		}
		t.Cells[i].Tool = &activity
	}
}
