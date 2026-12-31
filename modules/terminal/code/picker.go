package terminal

import (
	"errors"
	"fmt"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/appwire"
	"clara/pkg/core/prompt"
	"clara/pkg/tool/plan"
	"clara/pkg/tui"
)

type choice struct {
	id, label   string
	description string
	runtime     bool
}

type picker struct {
	outputs         []session.ToolActivity
	previous        *picker
	selection       appwire.Selection
	config          *configMenu
	number          *configNumber
	skillState      *skillManager
	history         *historySearch
	matches         []appwire.SearchMatch
	message         *appwire.MessagePage
	checklists      []*plan.State
	kind, title     string
	effortMode      prompt.Mode
	items           []choice
	selected        int
	startup, detail bool
	preview         string
	scroll          int
	followSelection bool
	followOutput    bool
}

func (p *picker) rows(view *painter, help string) []string {
	if p.config != nil {
		return listRows(view, p.configTitle(view.Width), p.items, p.selected, help, 0)
	}
	if p.kind == "effort" {
		return p.effortRows(view, help)
	}
	switch p.kind {
	case "setup", "provider", "model", "save-model":
		box := tui.Box{Title: p.title, Help: help, Focus: p.selected}
		for i, item := range p.items {
			box.Rows = append(box.Rows, menuRow(tui.SingleLine(item.label), i == p.selected))
		}
		if p.preview != "" {
			for _, line := range tui.Wrap(tui.SingleLine(p.preview), view.BoxWidth()) {
				box.Rows = append(box.Rows, tui.BoxRow{Text: line.Text, Style: tui.Dim})
			}
		}
		return view.InfoBox(box).Rows
	}
	return listRows(view, p.title, p.items, p.selected, help, 0)
}

func listRows(view *painter, title string, items []choice, selected int, help string, reserved int) []string {
	lines := []string{view.Style(tui.Bold, tui.Truncate(title, view.Width))}
	limit := min(8, max(1, view.ContentHeight()-2-reserved))
	start := min(max(0, selected-limit+1), max(0, len(items)-limit))
	for i := start; i < min(len(items), start+limit); i++ {
		prefix, style := "  ", ""
		if i == selected {
			prefix, style = "❯ ", tui.Accent
		}
		label := tui.SingleLine(items[i].label)
		if detail := tui.SingleLine(items[i].description); detail != "" {
			width := min(23, max(1, view.Width-4-tui.Width(detail)))
			label = fmt.Sprintf("%-*s  %s", width, tui.Truncate(label, width), detail)
		}
		lines = append(lines, view.Style(style, tui.Truncate(prefix+label, view.Width)))
	}
	if help != "" && view.ContentHeight() > 2+reserved {
		lines = append(lines, view.Style(tui.Dim, tui.Truncate(help, view.Width)))
	}
	return lines
}

func (a *app) handlePicker(input tui.Key) bool {
	p := a.picker
	if p.config != nil && (input.Code == "tab" || input.Code == "backtab") {
		if p.config.editor.HasProject {
			a.editConfig(p)
		}
		return false
	}
	if p.history != nil {
		a.handleHistorySearch(input)
		return false
	}
	if p.kind == "skills" || p.kind == "skill-toggle" {
		return a.handleSkillPicker(input)
	}
	if p.message != nil || p.kind == "output" || p.kind == "rewind" || p.kind == checklistPicker {
		return a.handleTranscriptPicker(input)
	}
	if input.Code == "escape" || input.Code == "ctrl-c" {
		if p.previous != nil && input.Code == "escape" {
			a.picker = p.previous
			return false
		}
		a.picker = nil
		return p.startup
	}
	if len(p.items) == 0 {
		return false
	}
	if p.number != nil && p.editNumber(input) {
		return false
	}
	if p.kind == "attachments" && (input.Code == "delete" || input.Code == "backspace") {
		index := 0
		for _, span := range a.editor.images {
			if span.pending {
				continue
			}
			if index == p.selected {
				a.editor.delete(span.start, span.end)
				break
			}
			index++
		}
		a.syncDraftImages()
		a.picker = nil
		if len(a.attachments) > 0 {
			a.manageAttachments()
		}
		return false
	}
	if (p.kind == "effort" || p.kind == planPicker) && input.Code == "text" && len(input.Text) == 1 && input.Text[0] >= '1' && input.Text[0] <= '9' {
		index := int(input.Text[0] - '1')
		if index < len(p.items) {
			p.selected = index
			return a.handlePicker(tui.Key{Code: "enter"})
		}
	}
	switch input.Code {
	case "up", "left":
		p.selected = max(0, p.selected-1)
	case "down", "right":
		p.selected = min(len(p.items)-1, p.selected+1)
	case "home":
		p.selected = 0
	case "end":
		p.selected = len(p.items) - 1
	case "page-up":
		p.selected = max(0, p.selected-8)
	case "page-down":
		p.selected = min(len(p.items)-1, p.selected+8)
	case "enter":
		selected := p.items[p.selected]
		switch p.kind {
		case "config":
			a.picker = p.configValues()
		case "config-value":
			a.saveConfig(p, selected.id)
		case "queue":
			a.picker = nil
			queue := a.inputQueue()
			for _, item := range queue.Pending {
				if item.ID == selected.id {
					a.restoreInput(item, queue.Version)
					return false
				}
			}
			a.hint = "Message already delivered or withdrawn"
		case "steps":
			a.picker = nil
			a.toggleSteps(selected.id)
		case "outputs":
			a.openOutput(p)
		case planPicker:
			a.selectPlanAction(selected.id, p.preview)
		case "search":
			if p.selected == len(p.matches) {
				a.searchConversations("")
				break
			}
			position := p.matches[p.selected].Position()
			position.Offset = max(0, position.Offset-60)
			a.readMessage(p, &position)
		case "resume":
			a.switchSession(selected.id, false, -1, "", "Resumed conversation")
		case "setup":
			a.picker = nil
			if selected.id == "cloud" {
				a.cloudCommand("/cloud login", "")
			} else {
				if err := a.openCatalog(CatalogRequest{}, true); err != nil {
					a.notice(err)
					a.openSetup()
				}
			}
		case "provider":
			a.showModels(selected.id)
		case "attachments":
			a.picker = nil
		case "model":
			sel := p.selection
			sel.Model = selected.id
			a.showEfforts(sel, prompt.Execute)
		case "effort":
			sel := p.selection
			switch {
			case selected.runtime:
				staged, err := a.host.Config.StageSelection(a.conv.Store.Meta().Selection(), sel.Provider, sel.Model, selected.id, false)
				if err != nil {
					a.notice(err)
					break
				}
				a.confirmSelection(staged, p)
			case p.effortMode != prompt.Plan:
				sel.Effort, sel.RuntimeMode = selected.id, ""
				a.showEfforts(sel, prompt.Plan)
			default:
				sel.PlanEffort = selected.id
				a.confirmSelection(sel, p)
			}
		case "save-model":
			if selected.id == "default" && p.preview != "" {
				a.notice(errors.New(p.preview))
				break
			}
			a.applySelection(p.selection, selected.id == "default")
		}
	}
	return false
}
