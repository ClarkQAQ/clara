package terminal

import (
	"encoding/json"
	"strings"
	"time"

	session "clara/internal/store/code"
	"clara/pkg/appwire"
	"clara/pkg/tool"
)

const (
	turnCompletedKind  = "turn-completed"
	threadForkedKind   = "thread-forked"
	modelChangedKind   = "model-changed"
	planCompletedKind  = "plan-completed"
	planCompletedLabel = "✓ Plan completed"
)

func resumeTranscriptCell(cell session.Cell) bool {
	if cell.Checklist != nil || (isChecklistTool(cell.Tool) && cell.Tool.Status == "failed") {
		return true
	}
	if cell.Tool != nil || len(cell.Attachments) > 0 {
		return false
	}
	switch cell.Kind {
	case "runtime", "team":
		return activityLabel(cell.Kind, cell.Text) != ""
	case "user", "assistant", "error", session.ProposedPlanKind, session.ContextCompactedKind, session.GoalUpdatedKind:
		return true
	case "notice":
		switch cell.Text {
		case "Interrupted", "Previous run interrupted before its final checkpoint was saved.",
			"[Display history truncated. Full messages remain in session context.]":
			return true
		}
	}
	return false
}

func turnCompletion(turn session.Turn) string {
	if turn.Status != "completed" {
		return ""
	}
	var seconds int64
	if turn.DurationMS != nil {
		seconds = *turn.DurationMS / 1000
	} else if !turn.StartedAt.IsZero() && !turn.FinishedAt.IsZero() {
		seconds = int64(turn.FinishedAt.Sub(turn.StartedAt) / time.Second)
	}
	if seconds <= 60 {
		return ""
	}
	return "Worked for " + elapsedSeconds(seconds)
}

func compactionCell(compaction *session.Compaction) session.Cell {
	return session.Cell{Kind: session.ContextCompactedKind, Compaction: compaction}
}

func compactionSince(store *session.Store, count uint64) *session.Compaction {
	if store.CompactionCount() == count {
		return nil
	}
	markers := store.Compactions()
	if len(markers) == 0 {
		return nil
	}
	return &markers[len(markers)-1].Compaction
}

func activityLabel(kind, text string) string {
	if kind == "runtime" {
		var state tool.RuntimeState
		if json.Unmarshal([]byte(text), &state) == nil {
			return "Persistent ∞ · " + strings.ReplaceAll(state.Phase, "_", " ")
		}
	} else {
		var e tool.TaskEvent
		if json.Unmarshal([]byte(text), &e) == nil && e.Kind != "result" {
			return singleLine(strings.TrimSpace(e.Name + " · " + e.Kind + " " + e.Tool))
		}
	}
	return ""
}

func transcriptCellText(cell session.Cell) string {
	if cell.Kind == "team" || cell.Kind == "runtime" {
		return activityLabel(cell.Kind, cell.Text)
	}
	if cell.Kind != session.ContextCompactedKind || (cell.Compaction == nil && cell.Text != "") {
		return cell.Text
	}
	label := "Context compacted"
	if cell.Compaction != nil && cell.Compaction.DurationMS != nil && *cell.Compaction.DurationMS >= 0 {
		label += " · " + elapsedSeconds(*cell.Compaction.DurationMS/1000)
	}
	return label
}

func modelChangeCells(previous, current appwire.Selection) []session.Cell {
	var cells []session.Cell
	add := func(label, from, to string) {
		if from != to {
			cells = append(cells, session.Cell{Kind: modelChangedKind, Text: label + " changed from " + from + " to " + to})
		}
	}
	from, to := previous.Model, current.Model
	if previous.Provider != current.Provider {
		from = modelWithProvider(session.Meta{Model: from, Provider: previous.Provider}, "")
		to = modelWithProvider(session.Meta{Model: to, Provider: current.Provider}, "")
	}
	add("Model", from, to)
	agent := func(selection appwire.Selection) string {
		label, _ := reasoningChoice(selection.Effort)
		if previous.RuntimeMode != current.RuntimeMode {
			return runtimeLabel(selection.RuntimeMode, label)
		}
		return label
	}
	plan := func(selection appwire.Selection) string {
		if selection.PlanEffort == "" && !selection.PlanModelDefault {
			return "Inherit Agent"
		}
		label, _ := reasoningChoice(selection.PlanEffort)
		return label
	}
	add("Agent reasoning effort", agent(previous), agent(current))
	add("Plan reasoning effort", plan(previous), plan(current))
	return cells
}

func (a *app) showModelChange(previous appwire.Selection) {
	if change, ok := a.conv.Store.ModelChangeSince(previous); ok {
		for _, cell := range modelChangeCells(change.Previous, change.Current) {
			a.view.cell(cell)
		}
	}
}

func transcriptBoundaries(meta session.Meta, compactions []session.CompactionMarker, goals []session.GoalMarker, changes []appwire.ModelChange) func(int) []session.Cell {
	forkAt, source := 0, singleLine(meta.Parent)
	if source != "" && meta.ForkPoint != nil {
		forkAt = meta.ForkPoint.AfterTurn
		if title := singleLine(meta.ForkPoint.Title); title != "" {
			source = title
		}
	}
	return func(afterTurn int) []session.Cell {
		var cells []session.Cell
		for _, afterFork := range [...]bool{false, true} {
			for len(compactions) > 0 && compactions[0].AfterTurn == afterTurn && compactions[0].AfterFork == afterFork {
				marker := compactions[0]
				cells = append(cells, compactionCell(&marker.Compaction))
				compactions = compactions[1:]
			}
			for len(goals) > 0 && goals[0].AfterTurn == afterTurn && goals[0].AfterFork == afterFork {
				cells = append(cells, goals[0].Cell)
				goals = goals[1:]
			}
			for len(changes) > 0 && changes[0].AfterTurn == afterTurn && changes[0].AfterFork == afterFork {
				cells = append(cells, modelChangeCells(changes[0].Previous, changes[0].Current)...)
				changes = changes[1:]
			}
			if !afterFork && source != "" && forkAt == afterTurn {
				cells = append(cells, session.Cell{Kind: threadForkedKind, Text: source})
				source = ""
			}
		}
		return cells
	}
}

func (p *painter) transcriptNoteRows(prefix, text string) []string {
	margin := widthOf(prefix)
	if p.width <= margin {
		prefix, margin = "", 0
	}
	var rows []string
	for i, line := range wrap(text, p.width-margin) {
		if i > 0 {
			prefix = strings.Repeat(" ", margin)
		}
		rows = append(rows, p.style(dim, prefix+truncate(line.text, max(1, p.width-margin))))
	}
	return append(rows, "")
}

func (p *painter) dividerRows(text string) []string {
	text = singleLine(text)
	if widthOf(text)+6 > p.width {
		return p.transcriptNoteRows("", text)
	}
	rule := p.width - widthOf(text) - 2
	line := strings.Repeat("─", rule/2) + " " + text + " " + strings.Repeat("─", rule-rule/2)
	return []string{p.style(dim, line), ""}
}
