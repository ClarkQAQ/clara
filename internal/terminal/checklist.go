package terminal

import (
	"fmt"
	"iter"
	"slices"
	"strings"
	"time"

	session "clara/internal/store/code"
	"clara/pkg/tool"
)

const (
	checklistPicker      = "checklist"
	checklistLiveKind    = "checklist-live"
	checklistSummaryKind = "checklist-summary"
	noChecklistHint      = "No checklist yet"
)

func isChecklistTool(activity *session.ToolActivity) bool {
	return activity != nil && activity.ParentToolCallID == "" && activity.Name == "update_plan" && (activity.Owner == "" || activity.Owner == "main")
}

// Preserve source indices for stream recovery. Older turns have only tool records.
func displayCells(turn session.Turn) iter.Seq2[int, session.Cell] {
	return func(yield func(int, session.Cell) bool) {
		last := -1
		for i, cell := range slices.Backward(turn.Cells) {
			if cell.Checklist != nil {
				last = i
				break
			}
		}
		for i, cell := range turn.Cells {
			if last >= 0 && isChecklistTool(cell.Tool) && cell.Tool.Status == "succeeded" {
				continue
			}
			if cell.Checklist != nil && i < last {
				cell.Kind = checklistSummaryKind
			}
			if !yield(i, cell) {
				return
			}
		}
	}
}

func checklistLabel(plan *tool.PlanState) string {
	done := 0
	for _, step := range plan.Steps {
		if step.Status == "completed" {
			done++
		}
	}
	return fmt.Sprintf("Checklist %d/%d", done, len(plan.Steps))
}

// Reserve the event's position in history while the newest version stays live.
func (a *app) updateChecklist(plan *tool.PlanState) {
	if a.hint == noChecklistHint {
		a.hint = ""
	}
	a.commitChecklist(checklistSummaryKind)
	a.checklist = plan
	a.view.rememberCell(session.Cell{Kind: checklistLiveKind, Checklist: plan})
	if p := a.picker; p != nil && p.kind == checklistPicker {
		if p.selected == len(p.checklists)-1 && p.scroll == 0 {
			p.selected++
		}
		p.checklists = append(p.checklists, plan)
	}
}

func (a *app) commitChecklist(kind string) {
	if a.checklist == nil {
		return
	}
	a.checklist = nil
	p := &a.view
	for i, cell := range slices.Backward(p.history) {
		if cell.Kind != checklistLiveKind {
			continue
		}
		p.history[i].Kind = kind
		// Reconcile the final answer with its checklist only once, at turn end.
		if kind == session.ChecklistKind && i != len(p.history)-1 {
			a.reflow = true
		} else {
			p.commit(p.cellRows(p.history[i])...)
		}
		return
	}
}

func (p *painter) checklistRows(plan *tool.PlanState, now time.Time) ([]string, int) {
	var rows []string
	focus := 0
	indent := "  "
	if p.width < 8 {
		indent = ""
	}
	for _, step := range plan.Steps {
		mark, style := "○", ""
		switch step.Status {
		case "completed":
			mark, style = "✓", dim
		case "in_progress":
			mark, style = "◌", accent
			if !now.IsZero() {
				mark = p.indicator(now)
			}
			focus = len(rows)
		}
		lead := indent + mark + " "
		if p.width < 4 {
			lead = ""
		}
		offset := widthOf(lead)
		width := max(1, p.width-offset)
		for _, line := range wrap(singleLine(step.Step), width) {
			rows = append(rows, p.style(style, lead+truncate(line.text, width)))
			lead = strings.Repeat(" ", offset)
		}
	}
	return rows, focus
}

func (p *painter) liveChecklistRows(plan *tool.PlanState, now time.Time, room int) []string {
	if room <= 0 {
		return nil
	}
	rows, focus := p.checklistRows(plan, now)
	if len(rows) < room {
		return append(rows, "")
	}
	if len(rows) == room {
		return rows
	}
	title := p.style(dim, truncate("  "+checklistLabel(plan)+" · /checklist", p.width))
	count := room - 1
	start := min(max(0, focus-count/2), len(rows)-count)
	return append([]string{title}, rows[start:start+count]...)
}

func (a *app) openChecklist() {
	var versions []*tool.PlanState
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
	if widthOf(title) > v.width {
		title = "v" + version + " · " + label
	}
	rows := []string{v.style(bold, truncate(title, v.width))}
	now := time.Time{}
	if plan == a.checklist {
		now = time.Now()
	}
	body, _ := v.checklistRows(plan, now)
	help := a.hints("←/→ Version  ↑/↓ Scroll  Esc Back")
	if widthOf(help) > v.width {
		help = a.hints("Esc  ←/→  ↑/↓")
	}
	available := v.contentHeight() - 1
	if available > 1 && help != "" {
		available--
	} else {
		help = ""
	}
	p.scroll = min(max(0, p.scroll), max(0, len(body)-available))
	rows = append(rows, body[p.scroll:min(len(body), p.scroll+available)]...)
	if help != "" {
		rows = append(rows, v.style(dim, truncate(help, v.width)))
	}
	return rows
}
