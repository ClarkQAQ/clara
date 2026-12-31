package terminal

import (
	"encoding/json"
	"strings"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/appwire"
	"clara/pkg/tool/run"
	"clara/pkg/tool/subagent"
	"clara/pkg/tui"
)

const (
	threadForkedKind  = "thread-forked"
	modelChangedKind  = "model-changed"
	planCompletedKind = "plan-completed"
)

func planCompletedCell(turn session.Turn) session.Cell {
	text := "Plan completed"
	if ms := turn.PlanDurationMS; ms != nil {
		duration := stepDuration(time.Duration(*ms) * time.Millisecond)
		if duration == "" {
			duration = "<1ms"
		}
		text += " (" + duration + ")"
	}
	return session.Cell{Kind: planCompletedKind, Text: text}
}

func resumeTranscriptCell(cell session.Cell) bool {
	if cell.Checklist != nil || (isChecklistTool(cell.Tool) && cell.Tool.Status == "failed") {
		return true
	}
	if t := cell.Tool; t != nil && (t.Group != "" || t.ScriptID != "" || t.OutputKnown || t.Name == "codemode") {
		return true
	}
	if cell.Tool != nil || cell.Kind == "attachments" {
		return false
	}
	switch cell.Kind {
	case "runtime", "team":
		return activityLabel(cell.Kind, cell.Text) != ""
	case "user", "assistant", "error", session.ThoughtKind, session.ProposedPlanKind, session.ContextCompactedKind, session.GoalUpdatedKind:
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

func compactionCell() session.Cell {
	return session.Cell{Kind: session.ContextCompactedKind}
}

func activityLabel(kind, text string) string {
	if kind == "runtime" {
		var state run.State
		if json.Unmarshal([]byte(text), &state) == nil {
			return persistentLabel + " · " + strings.ReplaceAll(state.Phase, "_", " ")
		}
	} else {
		var e subagent.Event
		if json.Unmarshal([]byte(text), &e) == nil && e.Kind != "result" {
			return tui.SingleLine(strings.TrimSpace(e.Name + " · " + e.Kind + " " + e.Tool))
		}
	}
	return ""
}

func transcriptCellText(cell session.Cell) string {
	if cell.Kind == "team" || cell.Kind == "runtime" {
		return activityLabel(cell.Kind, cell.Text)
	}
	if cell.Kind == session.ContextCompactedKind {
		return "Context compacted"
	}
	return cell.Text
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
		return runtimeLabel(selection.RuntimeMode, label)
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

func transcriptBoundaries(meta session.Meta, compactions []session.CompactionMarker, goals []session.GoalMarker, changes []appwire.ModelChange) func(int) []session.Cell {
	forkAt, source := 0, tui.SingleLine(meta.Parent)
	if source != "" && meta.ForkPoint != nil {
		forkAt = meta.ForkPoint.AfterTurn
		if title := tui.SingleLine(meta.ForkPoint.Title); title != "" {
			source = title
		}
	}
	return func(afterTurn int) []session.Cell {
		var cells []session.Cell
		for _, afterFork := range [...]bool{false, true} {
			for len(compactions) > 0 && compactions[0].AfterTurn == afterTurn && compactions[0].AfterFork == afterFork {
				cells = append(cells, compactionCell())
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
	margin := tui.Width(prefix)
	if p.Width <= margin {
		prefix, margin = "", 0
	}
	var rows []string
	for i, line := range tui.Wrap(text, p.Width-margin) {
		if i > 0 {
			prefix = strings.Repeat(" ", margin)
		}
		rows = append(rows, p.Style(tui.Dim, prefix+tui.Truncate(line.Text, max(1, p.Width-margin))))
	}
	return append(rows, "")
}

func (p *painter) dividerRows(text string) []string {
	text = tui.SingleLine(text)
	if tui.Width(text)+6 > p.Width {
		return p.transcriptNoteRows("", text)
	}
	rule := p.Width - tui.Width(text) - 2
	line := strings.Repeat("─", rule/2) + " " + text + " " + strings.Repeat("─", rule-rule/2)
	return []string{p.Style(tui.Dim, line), ""}
}
