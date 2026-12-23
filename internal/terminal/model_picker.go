package terminal

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"clara/pkg/appwire"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func (a *app) chooseModel(arg string) {
	c := a.host.Config
	if c.Options.SkipCloud || !c.CloudLoggedIn() && c.CloudProvider == "" && !c.CloudChanged() {
		a.modelPicker(arg)
		return
	}
	a.cloudCommand("/model", arg)
}

func (a *app) modelPicker(arg string) {
	config := a.host.Config
	if arg != "" {
		provider := config.ModelProvider
		name, effort := splitCommand(arg)
		if name == "--provider" {
			provider, arg = splitCommand(effort)
			name, effort = splitCommand(arg)
			if provider == "" || name == "" {
				a.notice(errors.New("usage: /model --provider ID MODEL [EFFORT]"))
				return
			}
			var err error
			config, err = config.SelectProvider(provider)
			if err != nil {
				a.notice(err)
				return
			}
		}
		profile, ok := config.Models[name]
		if !ok {
			a.notice(fmt.Errorf("model %q is not configured for %q", name, provider))
			return
		}
		if effort == "" {
			effort = string(profile.Effort)
		}
		meta := a.conv.Store.Meta()
		current := appwire.Selection{Provider: meta.Provider, Cloud: meta.Cloud, Model: meta.Model, Effort: meta.Effort,
			PlanEffort: meta.PlanEffort, PlanModelDefault: meta.PlanModelDefault, RuntimeMode: meta.RuntimeMode}
		sel, err := config.StageSelection(current, provider, name, effort, a.mode == prompt.Plan)
		if err != nil {
			a.notice(err)
			return
		}
		a.confirmSelection(sel, nil)
		return
	}

	var providers []string
	for id, p := range config.Providers {
		for _, m := range p.Models {
			if m.Visibility != "hidden" {
				providers = append(providers, id)
				break
			}
		}
	}
	switch len(providers) {
	case 0:
		if len(config.Providers) == 0 && len(config.Models) > 0 {
			a.showModels(config.ModelProvider)
		} else if config.CloudError == nil {
			a.notice(errors.New("no models available · use /login or configure a local provider"))
		}
	case 1:
		a.showModels(providers[0])
	default:
		p := &picker{kind: "provider", title: "Select provider"}
		slices.Sort(providers)
		for _, name := range providers {
			label := name
			if display := config.Providers[name].Name; display != "" {
				label = display
				if name != config.CloudProvider {
					label += " · " + name
				}
			}
			if name == config.ModelProvider {
				p.selected = len(p.items)
			}
			p.items = append(p.items, choice{id: name, label: label})
		}
		a.picker = p
	}
}

func (a *app) showModels(provider string) {
	config := a.host.Config
	if len(config.Providers) > 0 {
		var err error
		config, err = config.SelectProvider(provider)
		if err != nil {
			a.notice(err)
			return
		}
	}
	sel := appwire.Selection{Provider: provider, Cloud: provider != "" && provider == config.CloudProvider}
	p := &picker{kind: "model", title: "Select model", selection: sel, previous: a.picker}
	if provider != "" {
		p.title += " · " + provider
		if provider == config.CloudProvider && p.previous == nil {
			p.title += " · " + config.Providers[provider].Name
		}
	}
	var names []string
	for name, m := range config.Models {
		if m.Visibility != "hidden" {
			names = append(names, name)
		}
	}
	slices.SortFunc(names, func(a, b string) int {
		if config.Models[a].Priority != config.Models[b].Priority {
			return config.Models[a].Priority - config.Models[b].Priority
		}
		return strings.Compare(a, b)
	})
	meta := a.conv.Store.Meta()
	for i, name := range names {
		m := config.Models[name]
		label := name
		if m.DisplayName != "" && m.DisplayName != name {
			label = m.DisplayName + " · " + name
		}
		if m.Images() {
			label += " · image"
		}
		if m.Description != "" {
			label += " · " + m.Description
		}
		if name == meta.Model && provider == meta.Provider {
			p.selected = i
		}
		p.items = append(p.items, choice{id: name, label: label})
	}
	a.picker = p
}

func (a *app) confirmSelection(sel appwire.Selection, previous *picker) {
	p := &picker{kind: "save-model", title: "Save model selection", previous: previous, selection: sel,
		items: []choice{{id: "session", label: "Current session only"}, {id: "default", label: "Set as user default"}}}
	if err := a.host.Config.CanSaveSelection(sel); err != nil {
		p.items[1].label += " (unavailable)"
		p.preview = a.host.Config.Redact(err.Error())
	}
	a.picker = p
}

func (a *app) applySelection(sel appwire.Selection, save bool) {
	previous := a.conv.Store.Meta()
	if err := a.conv.ApplySelection(a.ctx, sel); err != nil {
		a.notice(err)
		return
	}
	a.picker = nil
	a.host.Config = a.conv.CurrentConfig()
	c := a.host.Config
	profile := c.Models[sel.Model]
	if !profile.Allows(model.ReasoningEffort(previous.Effort)) || !profile.Allows(model.ReasoningEffort(previous.PlanEffort)) {
		a.view.message("notice", "Unsupported reasoning settings were reset for the selected model.")
	}
	a.view.message("notice", "Model set to "+modelLabel(a.conv.Store.Meta())+" · Plan "+cmp.Or(a.conv.ModeEffort(prompt.Plan), "model default"))
	if save {
		a.operation("Saving user default", func(ctx context.Context) operationResult {
			if err := c.SaveSelection(ctx, sel); err != nil {
				return operationResult{err: fmt.Errorf("session updated, user default not saved: %w", err)}
			}
			return operationResult{label: "User default saved"}
		})
	}
}
