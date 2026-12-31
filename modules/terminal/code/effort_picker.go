package terminal

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tui"
)

func (a *app) showEfforts(sel appwire.Selection, mode prompt.Mode) {
	provider, name := sel.Provider, sel.Model
	config := a.host.Config
	if len(config.Providers) > 0 {
		var err error
		config, err = config.SelectProvider(provider)
		if err != nil {
			a.notice(err)
			return
		}
	}
	profile := config.Models[name]
	levels := profile.Levels()
	if !slices.Contains(levels, model.ReasoningEffort("")) {
		levels = append([]model.ReasoningEffort{""}, levels...)
	}
	meta := a.conv.Store.Meta()
	current := meta.Effort
	defaultEffort := string(profile.DefaultReasoningLevel)
	if defaultEffort == "" {
		defaultEffort = string(profile.Effort)
	}
	selected := string(profile.Effort)
	label := "Agent (1/2)"
	same := meta.Model == name && meta.Provider == provider
	markCurrent := same
	if mode == prompt.Plan {
		label = "Plan (2/2)"
		current = meta.PlanEffort
		if same && current == "" && meta.PlanModelDefault {
			label += " · model default (current)"
			markCurrent = false
		}
		defaultEffort = string(config.PlanEffort)
		if !profile.Allows(model.ReasoningEffort(defaultEffort)) {
			defaultEffort = string(profile.Effort)
		}
		selected = defaultEffort
	}
	if markCurrent && profile.Allows(model.ReasoningEffort(current)) {
		selected = current
	}
	if mode == prompt.Execute && core.UsesHighestEffort(meta.RuntimeMode) {
		markCurrent = false
	}
	p := &picker{previous: a.picker, kind: "effort", title: "Select Reasoning Level for " + name + " · " + label, selection: sel, effortMode: mode}
	for i, level := range levels {
		text, description := reasoningChoice(string(level))
		if display := profile.ReasoningLabels[string(level)]; display != "" {
			text = display
			if display != string(level) {
				text += " · " + string(level)
			}
		}
		if core.UsesHighestEffort(string(level)) {
			text += " (provider)"
		}
		if level == "" && mode == prompt.Plan {
			text = "Inherit Agent"
			agentLabel := sel.Effort
			if agentLabel == "" {
				agentLabel = "provider default"
			}
			description = "Use Agent reasoning: " + agentLabel
		}
		if string(level) == defaultEffort {
			text += " (default)"
		}
		if markCurrent && string(level) == current {
			text += " (current)"
		}
		if string(level) == selected {
			p.selected = i
		}
		p.items = append(p.items, choice{id: string(level), label: text, description: description})
	}
	if mode == prompt.Execute {
		for _, item := range []choice{
			{id: core.Swarm, runtime: true, label: "Swarm", description: "Highest reasoning with parallel agents"},
			{id: core.Persistent, runtime: true, label: persistentLabel, description: "Swarm with independent checks and fixes"},
		} {
			if item.id == meta.RuntimeMode {
				item.label += " (current)"
				p.selected = len(p.items)
			}
			p.items = append(p.items, item)
		}
	}
	a.picker = p
}

func reasoningChoice(level string) (string, string) {
	switch level {
	case "":
		return "Provider default", "Let the provider choose its reasoning level."
	case "none":
		return "None", "No additional reasoning, where supported."
	case "minimal":
		return "Minimal", "Smallest reasoning budget."
	case "low":
		return "Low", "Fast responses with lighter reasoning."
	case "medium":
		return "Medium", "Balance speed and reasoning depth."
	case "high":
		return "High", "Greater reasoning depth for complex problems."
	case "xhigh":
		return "Extra high", "More reasoning for demanding tasks."
	case "max":
		return "Max", "Highest supported reasoning effort."
	}
	first, size := utf8.DecodeRuneInString(level)
	return string(unicode.ToUpper(first)) + level[size:], "Provider-defined reasoning level."
}

func (p *picker) effortRows(v *painter, help string) []string {
	box := tui.Box{Title: p.title, Help: help, Focus: p.selected}
	leftWidth := 0
	for i, item := range p.items {
		label := fmt.Sprintf("%d. %s", i+1, tui.SingleLine(item.label))
		row := menuRow(label, i == p.selected)
		leftWidth = max(leftWidth, tui.Width(row.Text)+2)
		box.Rows = append(box.Rows, row)
	}
	if v.Width >= 45 {
		leftWidth = min(leftWidth, v.BoxWidth()*3/5)
		for i, row := range box.Rows {
			label := tui.Truncate(row.Text, leftWidth)
			box.Rows[i].Text = label + strings.Repeat(" ", max(1, leftWidth-tui.Width(label))) + tui.SingleLine(p.items[i].description)
		}
	}
	return v.InfoBox(box).Rows
}
