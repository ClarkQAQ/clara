package terminal

import (
	"errors"

	"clara/pkg/appwire"
	"clara/pkg/core/prompt"
	"clara/pkg/tool"
)

type choice struct {
	id, label   string
	description string
	runtime     bool
}

type picker struct {
	previous               *picker
	selection              appwire.Selection
	skillState             *skillManager
	chosen                 map[string]bool
	edit                   *skillDraftEditor
	savedSkill             *appwire.SavedSkill
	history                *historySearch
	matches                []appwire.SearchMatch
	message                *appwire.MessagePage
	checklists             []*tool.PlanState
	kind, title            string
	effortMode             prompt.Mode
	items                  []choice
	selected               int
	startup, detail        bool
	preview                string
	scroll                 int
	pageOffset, nextOffset int
	previousPages          []int
	more, followSelection  bool
}

func (p *picker) rows(view *painter, help string) []string {
	if p.kind == "effort" {
		return p.effortRows(view, help)
	}
	if p.kind == "save-model" && p.preview != "" {
		rows := listRows(view, p.title, p.items, p.selected, "", 1)
		for _, line := range wrap(p.preview, max(1, view.width-4)) {
			rows = append(rows, view.style(dim, truncate("    "+line.text, view.width)))
		}
		if help != "" {
			rows = append(rows, view.style(dim, truncate(help, view.width)))
		}
		return rows
	}
	return listRows(view, p.title, p.items, p.selected, help, 0)
}

func listRows(view *painter, title string, items []choice, selected int, help string, reserved int) []string {
	lines := []string{view.style(bold, truncate(title, view.width))}
	limit := min(8, max(1, view.contentHeight()-2-reserved))
	start := min(max(0, selected-limit+1), max(0, len(items)-limit))
	for i := start; i < min(len(items), start+limit); i++ {
		prefix, style := "  ", ""
		if i == selected {
			prefix, style = "❯ ", accent
		}
		lines = append(lines, view.style(style, truncate(prefix+singleLine(items[i].label), view.width)))
	}
	if help != "" && view.contentHeight() > 2+reserved {
		lines = append(lines, view.style(dim, truncate(help, view.width)))
	}
	return lines
}

func (a *app) handlePicker(input key) bool {
	p := a.picker
	if p.history != nil {
		a.handleHistorySearch(input)
		return false
	}
	if p.kind == "skills" || p.kind == "skill-toggle" {
		return a.handleSkillPicker(input)
	}
	if p.kind == "skill-edit" {
		a.editSkill(input)
		return false
	}
	if p.kind == "workflow" && input.code == "text" && input.text == " " {
		if id := p.items[p.selected].id; id != "" {
			if p.chosen[id] {
				delete(p.chosen, id)
			} else {
				p.chosen[id] = true
			}
		}
		return false
	}
	if p.message != nil || p.kind == "skill-preview" || p.kind == "rewind" || p.kind == "diff" || p.kind == checklistPicker {
		return a.handleTranscriptPicker(input)
	}
	if input.code == "escape" || input.code == "ctrl-c" {
		if p.previous != nil && input.code == "escape" {
			a.picker = p.previous
			return false
		}
		a.picker = nil
		return p.startup
	}
	if len(p.items) == 0 {
		return false
	}
	if p.kind == "attachments" && (input.code == "delete" || input.code == "backspace") {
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
	if (p.kind == "effort" || p.kind == planPicker) && input.code == "text" && len(input.text) == 1 && input.text[0] >= '1' && input.text[0] <= '9' {
		index := int(input.text[0] - '1')
		if index < len(p.items) {
			p.selected = index
			return a.handlePicker(key{code: "enter"})
		}
	}
	switch input.code {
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
		case planPicker:
			a.selectPlanAction(selected.id, p.preview)
		case "workflow":
			a.draftSkill(p, selected.id)
		case "skill-scope":
			a.previewSkill(p, selected.id)
		case "skill-saved":
			if selected.id != "" {
				if err := a.conv.SetSavedSkillEnabled(a.ctx, selected.id, p.savedSkill.RequestID, true); err != nil {
					a.notice(err)
					break
				}
				a.skillMenu = skillMenu{}
			}
			a.picker = nil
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
				a.cloudCommand("/login", "")
			} else {
				a.setup = newSetupForm(a.host.Config)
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
			if p.effortMode != prompt.Plan {
				if selected.runtime {
					sel.RuntimeMode = selected.id
				} else {
					sel.Effort = selected.id
				}
				a.showEfforts(sel, prompt.Plan)
			} else {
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
