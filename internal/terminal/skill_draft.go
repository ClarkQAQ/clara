package terminal

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	session "clara/internal/store/code"
	"clara/pkg/appwire"
)

type skillDraftEditor struct {
	draft  appwire.SkillDraft
	fields [3]editor
	field  int
}

func (a *app) workflowTurns(previous *picker, before int) {
	if a.conv.Store.TurnCount() == 0 {
		a.notice(errors.New("no completed turns"))
		return
	}
	a.operation("Loading completed turns", func(ctx context.Context) operationResult {
		p := &picker{kind: "workflow", title: "Select a successful workflow", previous: previous, chosen: previous.chosen}
		if p.chosen == nil {
			p.chosen = make(map[string]bool)
		}
		for {
			_, turns, next, err := session.HistoryPage(ctx, a.host.Config.Home, a.conv.Store.Meta().ID, before)
			if err != nil {
				return operationResult{err: err}
			}
			for _, turn := range turns {
				if turn.Status == "completed" && !turn.Internal && turn.Archived {
					p.items = append(p.items, choice{id: turn.ID, label: turn.Prompt})
				}
			}
			if next == 0 || len(p.items) > 0 {
				p.nextOffset = next
				break
			}
			before = next
		}
		if len(p.items) == 0 {
			return operationResult{err: errors.New("no completed turns with original messages")}
		}
		if p.nextOffset > 0 {
			p.items = append(p.items, choice{label: "Older turns"})
		}
		return operationResult{picker: p}
	})
}

func (a *app) workflowRows() []string {
	p := a.picker
	items := slices.Clone(p.items)
	for i, item := range items {
		if item.id == "" {
			continue
		}
		mark := "[ ] "
		if p.chosen[item.id] {
			mark = "[x] "
		}
		items[i].label = mark + item.label
	}
	return listRows(&a.view, p.title, items, p.selected, a.hints("Space Select   Enter Draft   Esc Back"), 0)
}

func (a *app) draftSkill(p *picker, target string) {
	if target == "" {
		a.workflowTurns(p, p.nextOffset)
		return
	}
	var turns []string
	for turn := range p.chosen {
		turns = append(turns, turn)
	}
	if len(turns) == 0 {
		turns = append(turns, target)
	}
	a.operation("Preparing skill draft", func(ctx context.Context) operationResult {
		draft, err := a.conv.DraftSkill(ctx, turns)
		if err != nil {
			return operationResult{err: err}
		}
		edit := &skillDraftEditor{draft: draft}
		for i, field := range []string{draft.Name, draft.Description, draft.Instructions} {
			edit.fields[i].replace(field)
		}
		edit.fields[2].at = 0
		return operationResult{picker: &picker{kind: "skill-edit", edit: edit, previous: p}}
	})
}

func (a *app) editSkill(input key) {
	p := a.picker
	e := p.edit
	switch input.code {
	case "escape", "ctrl-c":
		a.picker = p.previous
	case "tab":
		e.field = (e.field + 1) % len(e.fields)
	case "backtab":
		e.field = (e.field + len(e.fields) - 1) % len(e.fields)
	case "up", "down":
		delta := 1
		if input.code == "up" {
			delta = -1
		}
		e.fields[e.field].vertical(delta, a.view.width-2)
	case "enter":
		e.draft.Name, e.draft.Description, e.draft.Instructions = e.fields[0].text, e.fields[1].text, e.fields[2].text
		a.picker = &picker{kind: "skill-scope", title: "Skill location", previous: p, edit: e, items: []choice{{id: "project", label: "Project"}, {id: "personal", label: "Personal"}}}
	default:
		e.fields[e.field].key(input)
	}
}

func (a *app) skillEditLayout() layout {
	e, v := a.picker.edit, &a.view
	titles := []string{"Name", "Description", "Instructions"}
	title := fmt.Sprintf("Edit skill · %s (%d/%d)", titles[e.field], e.field+1, len(e.fields))
	view := layout{rows: []string{v.style(bold, truncate(title, v.width))}}
	view.append(v.inputLayout(e.fields[e.field], titles[e.field], v.contentHeight()-2))
	view.rows = append(view.rows, v.style(dim, truncate(a.hints("Tab Field   Enter Location   Esc Back"), v.width)))
	return view
}

func (a *app) previewSkill(p *picker, scope string) {
	draft := &p.edit.draft
	draft.Scope = scope
	preview := strings.Join([]string{draft.Name, draft.Description, draft.Instructions}, "\n\n")
	a.picker = &picker{kind: "skill-preview", title: "Preview · " + scope, preview: preview, previous: p, edit: p.edit}
}

func (a *app) saveSkill() {
	draft := a.picker.edit.draft
	a.operation("Saving skill", func(ctx context.Context) operationResult {
		saved, err := a.conv.SaveSkillDraft(ctx, draft)
		if err != nil {
			return operationResult{err: err}
		}
		p := &picker{kind: "skill-saved", savedSkill: &saved, title: "Saved · " + filepath.Base(saved.Source), items: []choice{{label: "Close"}}}
		if !saved.Enabled {
			p.items = append(p.items, choice{id: saved.Source, label: "Enable skill"})
		}
		return operationResult{picker: p}
	})
}
