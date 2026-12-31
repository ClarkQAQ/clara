package terminal

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"clara/internal/selected/settings/code"
	"clara/pkg/core"
	"clara/pkg/tui"
)

const pagerLinesKey = "tui.pager_lines"

func (a *app) pagerPageSize() int {
	return cmp.Or(a.pagerLines, a.host.Config.TUI.PagerPageSize())
}

func (a *app) applyPicker(result operationResult) {
	a.picker = result.picker
	if result.pagerLines > 0 {
		a.pagerLines = result.pagerLines
	}
}

type configMenu struct {
	editor *setting.Editor
	fields []configField
}

type configField struct {
	key, label string
	fallback   any
	values     []choice
}

type configNumber struct {
	draft            editor
	replace, invalid bool
}

func configFields(c setting.Config) []configField {
	return []configField{
		{key: "tui.prompt_suggestions", label: "Prompt suggestions", fallback: setting.Enabled(c.TUI.PromptSuggestions)},
		{key: "default_plan_mode", label: "Start in Plan mode", fallback: setting.Enabled(c.DefaultPlanMode)},
		{key: "disable_plan_mode_on_approval", label: "Exit Plan on approval", fallback: setting.Enabled(c.DisablePlanModeOnApproval)},
		{key: "runtime_mode", label: "Runtime mode", fallback: core.NormalizeRuntime(c.RuntimeMode), values: []choice{
			{id: "", label: "Standard"},
			{id: core.Swarm, label: "Swarm"},
			{id: core.Persistent, label: persistentLabel},
		}},
		{key: "tui.color", label: "Terminal color", fallback: cmp.Or(c.TUI.Color, "auto"), values: []choice{
			{id: "auto", label: "Auto"},
			{id: "always", label: "Always"},
			{id: "never", label: "Never"},
		}},
		{key: "tui.markdown", label: "Markdown", fallback: setting.Enabled(c.TUI.Markdown)},
		{key: "tui.animations", label: "Animations", fallback: setting.Enabled(c.TUI.Animations)},
		{key: "tui.show_tooltips", label: "Tooltips", fallback: setting.Enabled(c.TUI.ShowTooltips)},
		{key: "tui.expand_steps", label: "Expand steps in ACP", fallback: c.TUI.ExpandSteps},
		{key: pagerLinesKey, label: "Transcript page lines", fallback: c.TUI.PagerPageSize(), values: []choice{{id: "custom", label: "Custom"}}},
	}
}

func (f configField) option(value any) choice {
	id := fmt.Sprint(value)
	if f.key == pagerLinesKey {
		if lines, err := strconv.Atoi(id); err == nil && lines > 0 {
			return choice{id: "custom", label: id}
		}
	}
	for _, item := range f.values {
		if item.id == id {
			return item
		}
	}
	return choice{id: "invalid", label: "Invalid"}
}

func (a *app) editConfig(current *picker) {
	project := current != nil && !current.config.editor.Project
	editor, err := setting.OpenEditor(a.ctx, a.host.Config.Home, a.space.Cwd, project)
	if err != nil {
		a.notice(err)
		return
	}
	next, err := configPicker(editor)
	if err != nil {
		a.notice(err)
		return
	}
	if current != nil {
		if current.kind == "config-value" {
			next.selected = current.previous.selected
			next = next.configValues()
		} else {
			next.selected = current.selected
		}
	}
	a.picker = next
}

func (p *picker) configTitle(width int) string {
	tabs := "[Global]"
	if p.config.editor.Project {
		tabs = " Global   [Project]"
	} else if p.config.editor.HasProject {
		tabs += "   Project "
	}
	if p.kind == "config" {
		tabs += fmt.Sprintf("   %d/%d", p.selected+1, len(p.items))
		if width >= tui.Width("Settings   "+tabs) {
			tabs = "Settings   " + tabs
		}
	}
	if p.title != "" {
		tabs += " · " + p.title
	}
	return tabs
}

func configPicker(editor *setting.Editor) (*picker, error) {
	inherited, err := editor.InheritedSettings()
	if err != nil {
		return nil, err
	}
	menu := &configMenu{editor: editor, fields: configFields(inherited)}
	p := &picker{kind: "config", config: menu}
	source := "Default"
	if editor.Project {
		source = "Inherit"
	}
	for i := range menu.fields {
		field := &menu.fields[i]
		if len(field.values) == 0 {
			field.values = []choice{{id: "true", label: "On"}, {id: "false", label: "Off"}}
		}
		value, set, err := editor.Get(field.key)
		if err != nil {
			return nil, err
		}
		reset := choice{id: "inherit", label: source + " (" + field.option(field.fallback).label + ")"}
		current := reset
		if set {
			current = field.option(value)
		}
		field.values = append([]choice{reset}, field.values...)
		p.items = append(p.items, choice{id: current.id, label: field.label, description: current.label})
	}
	return p, nil
}

func (p *picker) configValues() *picker {
	field := p.config.fields[p.selected]
	current := p.items[p.selected]
	values := &picker{
		kind: "config-value", title: field.label + " · " + field.key,
		items: slices.Clone(field.values), previous: p, config: p.config,
	}
	if field.key == pagerLinesKey {
		values.number = &configNumber{replace: true}
		if current.id == "custom" {
			values.number.draft.replace(current.description)
			values.items[1].description = current.description
		}
	}
	for i, item := range values.items {
		if item.id == current.id {
			values.selected = i
			values.items[i].label += " · current"
		}
	}
	return values
}

func (p *picker) editNumber(input tui.Key) bool {
	n := p.number
	switch input.Code {
	case "text", "paste":
		p.selected = 1
		if n.replace {
			n.draft.replace("")
		}
		if input.Code == "paste" {
			input.Text = tui.SingleLine(input.Text)
		}
	case "home", "end", "newline":
		return false
	}
	if p.selected != 1 || !n.draft.key(input) {
		return false
	}
	n.replace, n.invalid = false, false
	return true
}

func (p *picker) numberLayout(view *painter, help string) tui.Layout {
	prefix := inputPrefix(view.Width)
	if view.Width > 12 {
		prefix += "Custom  "
	}
	rows := p.rows(view, "")
	panel := view.inputLayoutWithPrefix(p.number.draft, "Positive integer", 1, prefix).Prepend(rows[:len(rows)-1])
	if p.number.invalid {
		panel.Rows = append(panel.Rows, view.Style(tui.Red, tui.Truncate("Enter a positive integer", view.Width)))
	} else if help != "" {
		panel.Rows = append(panel.Rows, view.Style(tui.Dim, tui.Truncate(help, view.Width)))
	}
	return panel
}

func (a *app) saveConfig(p *picker, value string) {
	if value == "custom" {
		lines, err := strconv.Atoi(p.number.draft.text)
		if err != nil || lines <= 0 {
			p.number.invalid, p.number.replace = true, true
			return
		}
		value = strconv.Itoa(lines)
	}
	parent := p.previous
	editor := parent.config.editor
	key := parent.config.fields[parent.selected].key
	config, cwd := a.host.Config, a.space.Cwd
	a.picker = nil
	a.operation("Saving settings", func(ctx context.Context) operationResult {
		var err error
		if value == "inherit" {
			err = editor.Unset(ctx, key)
		} else {
			err = editor.Set(ctx, key, value)
		}
		next, refreshErr := configPicker(editor)
		if refreshErr != nil {
			return operationResult{err: errors.Join(err, refreshErr)}
		}
		next.selected = parent.selected
		if err == nil && key == pagerLinesKey {
			lines, err := config.SavedPagerPageSize(ctx, cwd)
			if err != nil {
				return operationResult{picker: next, err: fmt.Errorf("settings saved but could not reload page size: %w", err)}
			}
			next.title = "Saved · " + stepCount(lines, "line") + " per page"
			return operationResult{picker: next, pagerLines: lines}
		}
		if err == nil {
			next.title = "Saved for next launch"
		}
		return operationResult{picker: next, err: err}
	})
}
