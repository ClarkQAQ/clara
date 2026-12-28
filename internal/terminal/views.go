package terminal

import (
	"context"
	"fmt"
	"time"

	session "clara/internal/store/code"
)

func (a *app) chooseSkill() {
	if a.editor.at > 0 && a.editor.text[a.editor.at-1] != ' ' && a.editor.text[a.editor.at-1] != '\n' {
		a.editor.insert(" ")
	}
	a.editor.insert("$")
	a.skillMenu = skillMenu{}
}

func (a *app) diffPage(section, offset int) {
	var previous []int
	if current := a.picker; current != nil && current.kind == "diff" && current.selected == section {
		previous = append(previous, current.previousPages...)
		if offset > current.pageOffset {
			previous = append(previous, current.pageOffset)
		} else if offset < current.pageOffset && len(previous) > 0 {
			previous = previous[:len(previous)-1]
		}
	}
	a.picker = nil
	a.operation("Loading diff", func(ctx context.Context) operationResult {
		kind := []string{"staged", "unstaged", "untracked"}[section]
		text, more, err := a.space.DiffPage(ctx, kind, offset)
		if err != nil {
			return operationResult{err: err}
		}
		if text == "" {
			text = "No " + kind + " changes."
		}
		return operationResult{picker: &picker{kind: "diff", title: "Git diff · " + kind, preview: text, selected: section, pageOffset: offset, previousPages: previous, more: more, nextOffset: offset + len(text)}}
	})
}

func (a *app) previewRows() []string {
	p, v := a.picker, &a.view
	lines := []string{v.style(bold, truncate(p.title, v.width))}
	rows := v.messageRows(p.kind, p.preview)
	height := max(1, v.contentHeight()-2)
	if p.followOutput {
		p.scroll = len(rows)
	}
	p.scroll = min(max(0, p.scroll), max(0, len(rows)-height))
	lines = append(lines, rows[p.scroll:min(len(rows), p.scroll+height)]...)
	help := "↑/↓ Scroll  Tab Section  n/p Page  Esc Back"
	if p.kind == "output" {
		help = "↑/↓ Scroll  y Copy  Esc Back"
	} else if p.message != nil {
		help = "↑/↓ Scroll  ←/→ Message  n/p Page  Esc Results"
	} else if p.more {
		help = "More changes · " + help
	}
	lines = append(lines, v.style(dim, truncate(a.hints(help), v.width)))
	return lines[:min(len(lines), v.contentHeight())]
}

func (a *app) rewindRows() []string {
	p, v := a.picker, &a.view
	var lines []string
	selectedStart, selectedEnd := 0, 0
	selectedTurn := a.prompts[p.selected].turn
	count := a.conv.Store.TurnCount()
	boundary := transcriptBoundaries(a.conv.Store.Meta(), a.conv.Store.Compactions(), a.conv.Store.GoalMarkers(), a.conv.Store.ModelChanges())
	for i := 0; i <= count; i++ {
		if p.detail {
			for _, cell := range boundary(i) {
				lines = append(lines, v.cellRows(cell)...)
			}
		}
		if i == count {
			break
		}
		turn, err := a.conv.Store.ReadTurn(i)
		if err != nil {
			lines = append(lines, v.style(dim, truncate("[Unavailable turn]", v.width)))
			continue
		}
		start := len(lines)
		if !turn.Internal {
			lines = append(lines, v.cellRows(promptCell(turn.Prompt, turn.Attachments))...)
		}
		lines = append(lines, v.attachmentHistory(turn.Attachments)...)
		if i == selectedTurn {
			selectedStart = start
			for j := start; j < len(lines); j++ {
				lines[j] = v.style(accent+bold, stripStyles(lines[j]))
			}
		}
		var cells []session.Cell
		for _, cell := range displayCells(turn) {
			if p.detail || cell.Kind == "assistant" || cell.Kind == "user" || cell.Kind == session.ProposedPlanKind {
				cells = append(cells, cell)
			}
		}
		for b := range v.blocks(cells) {
			lines = append(lines, b.rows(v, time.Now())...)
		}
		if turn.PlanCompleted {
			lines = append(lines, v.messageRows(planCompletedKind, planCompletedLabel)...)
		}
		if i == selectedTurn {
			selectedEnd = len(lines)
		}
	}
	height := max(1, v.contentHeight()-2)
	if p.followSelection {
		p.scroll = max(0, selectedStart-min(2, height/4))
		if selectedEnd-selectedStart < height {
			p.scroll = max(0, min(p.scroll, selectedEnd-height))
		}
		p.followSelection = false
	}
	p.scroll = min(max(0, p.scroll), max(0, len(lines)-height))
	result := []string{v.style(dim, truncate(fmt.Sprintf("Edit a previous message · %d/%d", p.selected+1, len(a.prompts)), v.width))}
	result = append(result, lines[p.scroll:min(len(lines), p.scroll+height)]...)
	result = append(result, v.style(dim, truncate(a.hints("←/→ Message  ↑/↓ Scroll  Ctrl+T Details  Enter Edit  Esc Cancel"), v.width)))
	return result[:min(len(result), v.contentHeight())]
}

func (a *app) reloadRunDisplay(turn *session.Turn) {
	a.toolGroup = nil
	start := max(0, a.runHistoryStart-a.view.droppedCells)
	if start <= len(a.view.history) {
		a.view.history = a.view.history[:start]
		a.view.sourceBytes = 0
		for _, cell := range a.view.history {
			a.view.sourceBytes += cell.DisplayBytes()
		}
	}
	if !turn.Internal {
		a.view.rememberCell(promptCell(turn.Prompt, turn.Attachments))
	}
	a.replayAttachments(turn.Attachments)
	a.runGoalMarkers = nil
	a.checklist = nil
	a.stepHistoryStart = a.view.droppedCells + len(a.view.history)
	for i, cell := range displayCells(*turn) {
		if cell.Kind == session.ChecklistKind {
			a.checklist = cell.Checklist
			cell.Kind = checklistLiveKind
		}
		if cell.Tool != nil {
			a.refreshOutput(*cell.Tool)
			if cell.Tool.Active() || len(a.toolGroup) > 0 {
				a.view.rememberStep(cell.Tool.Key(), a.toolGroup)
				a.toolGroup = append(a.toolGroup, *cell.Tool)
				continue
			}
		}
		a.view.rememberCell(cell)
		if cell.Kind == session.GoalUpdatedKind {
			a.runGoalMarkers = append(a.runGoalMarkers, cell.Text)
		}
		if len(turn.StreamedCells) == 0 || i < turn.StreamedCells[0] {
			a.stepHistoryStart = a.view.droppedCells + len(a.view.history)
		}
	}
	if a.picker != nil && a.picker.kind == checklistPicker {
		a.openChecklist()
	}
	a.thoughts = turn.Thoughts.Clone()
	a.stream, a.committedRows = turn.Partial, nil
	a.streamID = ""
	a.sawText = turn.Staged || turn.Partial != "" || turn.StreamedText != ""
	a.activity.thinking = !a.sawText && len(a.toolGroup) == 0 && len(a.thoughts.Pending(time.Time{})) > 0
	a.view.rebuild()
}

func (a *app) handleTranscriptPicker(input key) bool {
	p := a.picker
	if p.kind == "output" {
		switch input.code {
		case "end":
			p.followOutput = true
		case "up", "page-up", "home":
			p.followOutput = false
		}
	}
	if input.code == "escape" || input.code == "ctrl-c" {
		a.picker = nil
		if (p.message != nil || p.kind == "output") && input.code == "escape" {
			a.picker = p.previous
		}
		if p.kind == "rewind" {
			a.view.rebuild()
		}
		return false
	}
	switch input.code {
	case "up":
		p.scroll = max(0, p.scroll-1)
	case "down":
		p.scroll++
	case "page-up":
		p.scroll = max(0, p.scroll-max(1, a.view.contentHeight()-3))
	case "page-down":
		p.scroll += max(1, a.view.contentHeight()-3)
	case "home":
		p.scroll = 0
	case "end":
		p.scroll = int(^uint(0) >> 1)
	case "left", "right":
		if p.message != nil {
			anchor := p.message.Next
			if input.code == "left" {
				anchor = p.message.Previous
			}
			a.readMessage(p.previous, anchor)
		} else if p.kind == "rewind" || p.kind == checklistPicker {
			delta := 1
			if input.code == "left" {
				delta = -1
			}
			if p.kind == checklistPicker {
				p.selected = min(max(0, p.selected+delta), len(p.checklists)-1)
				p.scroll = 0
				break
			}
			p.selected = min(max(0, p.selected+delta), len(a.prompts)-1)
			p.followSelection = true
		}
	case "ctrl-t":
		if p.kind == "rewind" {
			p.detail = !p.detail
			p.followSelection = true
		}
	case "tab", "backtab":
		if p.kind == "diff" {
			next := (p.selected + 1) % 3
			if input.code == "backtab" {
				next = (p.selected + 2) % 3
			}
			a.diffPage(next, 0)
		}
	case "text":
		if p.kind == "output" && input.text == "y" {
			a.copyOutput(p.preview)
			break
		}
		if p.message != nil {
			switch input.text {
			case "n":
				a.readMessage(p.previous, p.message.Continue)
			case "p":
				a.readMessage(p.previous, p.message.Earlier)
			}
		} else if p.kind == "diff" {
			if input.text == "n" && p.more {
				a.diffPage(p.selected, p.nextOffset)
			}
			if input.text == "p" && len(p.previousPages) > 0 {
				a.diffPage(p.selected, p.previousPages[len(p.previousPages)-1])
			}
		}
	case "enter":
		if p.kind == "rewind" {
			index := a.prompts[p.selected].turn
			turn, err := a.conv.Store.ReadTurn(index)
			if err != nil {
				a.notice(err)
				return false
			}
			a.switchSession("", true, index, turn.Prompt, "Rewound conversation", turn.Attachments...)
		}
	}
	return false
}

func stripStyles(text string) string {
	return ansiStyle.ReplaceAllString(text, "")
}
