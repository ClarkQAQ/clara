package terminal

import (
	"fmt"
	"strings"
	"time"

	session "clara/internal/selected/coding/code/store"
	plantool "clara/pkg/tool/plan"
	"clara/pkg/tui"
)

const (
	checklistPicker = "checklist"
	noChecklistHint = "No checklist yet"
)

func isChecklistTool(activity *session.ToolActivity) bool {
	return activity != nil && activity.ParentToolCallID == "" && activity.Name == "clara__plan__update" && (activity.Owner == "" || activity.Owner == "main")
}

func checklistOnlyScript(parent session.ToolActivity, calls []session.ToolActivity) bool {
	if len(calls) == 0 || parent.CallCount > len(calls) || parent.Output != "" && parent.Output != calls[0].Output {
		return false
	}
	succeeded := func(t session.ToolActivity) bool {
		return t.Status == "succeeded" && (t.Owner == "" || t.Owner == "main") &&
			t.Error == "" && t.Omitted == 0 && !t.OutputIncomplete && t.OutputSaveError == "" && t.DetailSaveError == ""
	}
	if !succeeded(parent) {
		return false
	}
	for _, call := range calls {
		if call.Name != "clara__plan__update" || !succeeded(call) {
			return false
		}
	}
	return true
}

func checklistLabel(plan *plantool.State) string {
	done := 0
	for _, step := range plan.Steps {
		if step.Status == "completed" {
			done++
		}
	}
	return fmt.Sprintf("Checklist %d/%d", done, len(plan.Steps))
}

func (a *app) updateChecklist(plan *plantool.State) {
	if a.hint == noChecklistHint {
		a.hint = ""
	}
	a.flushStream()
	a.checklist = plan
	a.view.cell(session.Cell{Kind: session.ChecklistKind, Checklist: plan})
	if p := a.picker; p != nil && p.kind == checklistPicker {
		if p.selected == len(p.checklists)-1 && p.scroll == 0 {
			p.selected++
		}
		p.checklists = append(p.checklists, plan)
	}
}

func (p *painter) checklistRows(plan *plantool.State, now time.Time) []string {
	var rows []string
	indent := "  "
	if p.Width < 8 {
		indent = ""
	}
	for _, step := range plan.Steps {
		mark, style := "○", ""
		switch step.Status {
		case "completed":
			mark, style = "✓", tui.Dim
		case "in_progress":
			mark, style = "◌", tui.Accent
			if !now.IsZero() {
				mark = p.indicator(now)
			}
		}
		lead := indent + mark + " "
		if p.Width < 4 {
			lead = ""
		}
		offset := tui.Width(lead)
		width := max(1, p.Width-offset)
		for _, line := range tui.Wrap(tui.SingleLine(step.Step), width) {
			rows = append(rows, p.Style(style, lead+tui.Truncate(line.Text, width)))
			lead = strings.Repeat(" ", offset)
		}
	}
	return rows
}

func (a *app) openChecklist() {
	var versions []*plantool.State
	for _, cell := range a.view.history {
		if cell.Checklist != nil {
			versions = append(versions, cell.Checklist)
		}
	}
	if len(versions) == 0 {
		a.picker = nil
		a.hint = noChecklistHint
		return
	}
	a.picker = &picker{kind: checklistPicker, checklists: versions, selected: len(versions) - 1}
}

func (a *app) checklistPanelRows() []string {
	p, v := a.picker, &a.view
	plan := p.checklists[p.selected]
	version := fmt.Sprintf("%d/%d", p.selected+1, len(p.checklists))
	label := checklistLabel(plan)
	title := label + " · Version " + version
	if tui.Width(title) > v.Width {
		title = "v" + version + " · " + label
	}
	rows := []string{v.Style(tui.Bold, tui.Truncate(title, v.Width))}
	now := time.Time{}
	if plan == a.checklist {
		now = time.Now()
	}
	body := v.checklistRows(plan, now)
	help := a.hints("←/→ Version  ↑/↓ Scroll  Esc Back")
	if tui.Width(help) > v.Width {
		help = a.hints("Esc  ←/→  ↑/↓")
	}
	available := v.ContentHeight() - 1
	if available > 1 && help != "" {
		available--
	} else {
		help = ""
	}
	p.scroll = min(max(0, p.scroll), max(0, len(body)-available))
	rows = append(rows, body[p.scroll:min(len(body), p.scroll+available)]...)
	if help != "" {
		rows = append(rows, v.Style(tui.Dim, tui.Truncate(help, v.Width)))
	}
	return rows
}
