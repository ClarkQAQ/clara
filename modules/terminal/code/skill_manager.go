package terminal

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"clara/internal/selected/coding/code"
	"clara/pkg/tui"
)

type skillManager struct {
	skills   []coding.Skill
	query    editor
	selected int
}

func (a *app) skillsMenu() {
	a.picker = &picker{kind: "skills", title: "Skills", items: []choice{
		{id: "list", label: "List skills"}, {id: "toggle", label: "Enable/Disable Skills"},
	}}
}

func (a *app) manageSkills() {
	skills, err := a.conv.ManageSkills(a.ctx)
	if err != nil {
		a.notice(err)
		return
	}
	a.picker = &picker{kind: "skill-toggle", title: "Enable/Disable Skills", skillState: &skillManager{skills: skills}}
}

func (s *skillManager) matches() []int {
	var result []int
	query := strings.ToLower(s.query.text)
	for i, skill := range s.skills {
		if strings.Contains(strings.ToLower(skill.Name+" "+skill.Description), query) {
			result = append(result, i)
		}
	}
	return result
}

func (a *app) handleSkillPicker(input tui.Key) bool {
	p := a.picker
	if input.Code == "escape" || input.Code == "ctrl-c" {
		if p.kind == "skill-toggle" {
			a.skillsMenu()
		} else {
			a.picker = nil
		}
		return false
	}
	if p.kind == "skills" {
		switch input.Code {
		case "up", "down":
			p.selected = 1 - p.selected
		case "text":
			if input.Text == "1" || input.Text == "2" {
				p.selected = int(input.Text[0] - '1')
				return a.handleSkillPicker(tui.Key{Code: "enter"})
			}
		case "enter":
			switch p.items[p.selected].id {
			case "list":
				a.picker = nil
				a.chooseSkill()
			case "toggle":
				a.manageSkills()
			}
		}
		return false
	}
	s := p.skillState
	matches := s.matches()
	s.selected = min(s.selected, max(0, len(matches)-1))
	switch input.Code {
	case "up", "down":
		if len(matches) > 0 {
			delta := 1
			if input.Code == "up" {
				delta = -1
			}
			s.selected = (s.selected + delta + len(matches)) % len(matches)
		}
	case "home":
		s.selected = 0
	case "end":
		s.selected = max(0, len(matches)-1)
	case "page-up":
		s.selected = max(0, s.selected-8)
	case "page-down":
		s.selected = min(max(0, len(matches)-1), s.selected+8)
	case "enter":
		a.toggleSkill(s, matches)
	case "text":
		if input.Text == " " {
			a.toggleSkill(s, matches)
		} else {
			s.query.key(input)
			s.selected = 0
		}
	default:
		s.query.key(input)
		s.selected = 0
	}
	return false
}

func (a *app) toggleSkill(s *skillManager, matches []int) {
	if len(matches) == 0 {
		return
	}
	skill := &s.skills[matches[s.selected]]
	ctx, cancel := context.WithTimeout(a.ctx, cmp.Or(a.host.Config.Timeouts.SessionWrite(), 2*time.Second))
	defer cancel()
	if err := a.conv.SetSkillEnabled(ctx, skill.Source, !skill.Enabled); err != nil {
		a.notice(err)
		return
	}
	skill.Enabled = !skill.Enabled
	a.skillMenu = skillMenu{}
}

func (a *app) skillPickerLayout() tui.Layout {
	p, v := a.picker, &a.view
	rows := []string{v.Style(tui.Bold, tui.Truncate("  "+p.title, v.Width))}
	if p.kind == "skills" {
		rows = append(rows, v.Style(tui.Dim, tui.Truncate("  Choose an action", v.Width)), "")
		for i, item := range p.items {
			prefix, style := "  ", ""
			if i == p.selected {
				prefix, style = "❯ ", tui.Accent+tui.Bold
			}
			left := fmt.Sprintf("%s%d. %s", prefix, i+1, item.label)
			if v.Width >= 52 && i == 0 {
				left += strings.Repeat(" ", max(2, 30-tui.Width(left))) + "Tip: press $ to open this list directly."
			}
			rows = append(rows, v.Style(style, tui.Truncate(left, v.Width)))
		}
		rows = append(rows, "", v.Style(tui.Dim, tui.Truncate(a.hints("  Press Enter to confirm or Esc to go back"), v.Width)))
		return tui.Layout{Rows: rows}
	}
	s := p.skillState
	rows = append(rows, v.Style(tui.Dim, tui.Truncate("  Turn skills on or off. Your changes are saved automatically.", v.Width)))
	if v.ContentHeight() < 6 {
		rows = nil
	}
	view := tui.Layout{Rows: rows}
	view.Append(v.inputLayout(s.query, "Type to search skills", 1))
	matches := s.matches()
	s.selected = min(s.selected, max(0, len(matches)-1))
	limit := min(8, max(0, v.ContentHeight()-len(view.Rows)-2))
	start := min(max(0, s.selected-limit+1), max(0, len(matches)-limit))
	for at := start; at < min(len(matches), start+limit); at++ {
		skill := s.skills[matches[at]]
		prefix, style, mark := "  ", "", " "
		if at == s.selected {
			prefix, style = "❯ ", tui.Accent+tui.Bold
		}
		if skill.Enabled {
			mark = "x"
		}
		line := fmt.Sprintf("%s[%s] %s", prefix, mark, tui.SingleLine(skill.Name))
		if v.Width >= 48 {
			line += strings.Repeat(" ", max(2, min(30, v.Width/2)-tui.Width(line))) + tui.SingleLine(skill.Description)
		}
		view.Rows = append(view.Rows, v.Style(style, tui.Truncate(line, v.Width)))
	}
	if len(matches) == 0 && limit > 0 {
		view.Rows = append(view.Rows, v.Style(tui.Dim, tui.Truncate("  No matching skills", v.Width)))
	}
	keys := a.host.Config.TUI
	help := fmt.Sprintf("  Space/Enter Toggle   %s/%s Select   Esc Back", keys.Hint("picker", "previous"), keys.Hint("picker", "next"))
	view.Rows = append(view.Rows, "", v.Style(tui.Dim, tui.Truncate(a.hints(help), v.Width)))
	return view
}
