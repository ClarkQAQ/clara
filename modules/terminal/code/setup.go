package terminal

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"clara/internal/selected/settings/code"
	"clara/pkg/appwire"
)

type setupForm struct {
	*catalogPage
	catalog             *setting.Catalog
	initial             bool
	root                CatalogRequest
	current             appwire.Selection
	validation, loading string
	cancelled           bool
}

type catalogPage struct {
	previous             *catalogPage
	req                  CatalogRequest
	kind                 string
	selected             int
	fields               map[string]*editor
	advanced, keyChanged bool
	search               editor
	candidates           []setting.ModelCandidate
	checked              map[string]bool
}

type catalogItem struct {
	action, label, provider, model string
}

type catalogMenu struct {
	title   string
	details []string
	items   []catalogItem
}

func (m *catalogMenu) add(action, label string) {
	m.items = append(m.items, catalogItem{action: action, label: label})
}

func (s *setupForm) push(kind string, r CatalogRequest) {
	s.catalogPage = &catalogPage{kind: kind, req: r, previous: s.catalogPage}
	s.validation = ""
}

func (a *app) openCatalog(r CatalogRequest, initial bool) error {
	cfg := a.host.Config
	if initial && r.Kind == "" {
		r.Kind, r.Action = "provider", "add"
		for id, p := range cfg.Providers {
			if id != cfg.CloudProvider && p.BaseURL != "" && len(p.Models) == 0 {
				r.Action = "list"
				if !strings.HasPrefix(cfg.Origins["model_providers."+id], cfg.Home) {
					r.Project = true
				}
			}
		}
	}
	catalog, err := cfg.OpenCatalog(a.ctx, r.Project)
	if err != nil {
		return err
	}
	s := &setupForm{catalog: catalog, initial: initial, root: r}
	if a.conv != nil {
		s.current = a.conv.Store.Meta().Selection()
	}
	if r.Kind == "model" && r.Action != "" && r.Action != "list" && r.Provider == "" {
		id := cmp.Or(s.current.Provider, catalog.Config.ModelProvider)
		if _, ok := catalog.Config.Providers[id]; ok && (id != catalog.Config.CloudProvider || r.Action == "show") {
			r.Provider = id
		}
	}
	if err := s.route(r); err != nil {
		return err
	}
	a.setup = s
	if s.kind == "source" && r.Action == "fetch" {
		a.fetchModels()
	}
	if (s.kind == "models" || s.kind == "model" || s.kind == "provider") && catalog.Config.CloudProvider != "" && (r.Provider == "" || r.Provider == catalog.Config.CloudProvider) {
		a.refreshCatalogCloud()
	}
	return nil
}

func (a *app) refreshCatalogCloud() {
	s := a.setup
	catalog := s.catalog
	s.loading = "Refreshing Cloud models"
	a.operation(s.loading, func(ctx context.Context) operationResult {
		updated, err := catalog.Config.RefreshCloud(ctx)
		return operationResult{catalogDone: func() {
			s.loading = ""
			if s.cancelled {
				s.cancelled = false
				return
			}
			if err != nil {
				s.validation = err.Error()
				return
			}
			catalog.Config = updated
			if updated.CloudError != nil {
				s.validation = updated.CloudError.Error()
			}
		}}
	})
}

func (s *setupForm) route(r CatalogRequest) error {
	cfg := s.catalog.Config
	if r.Kind == "provider" && r.Action == "add" {
		s.providerForm(r)
		return nil
	}
	if r.Provider == "" {
		if r.Kind == "model" && (r.Action == "list" || r.Action == "") {
			s.push("models", r)
		} else {
			s.push("providers", r)
		}
		return nil
	}
	p, ok := cfg.Providers[r.Provider]
	if !ok {
		return fmt.Errorf("provider %q is not configured", r.Provider)
	}
	if r.Provider == cfg.CloudProvider && r.Action != "" && r.Action != "list" && r.Action != "show" {
		return errors.New("the Clara Cloud catalog is read-only")
	}
	if r.Kind == "model" {
		if r.Action == "add" || r.Action == "fetch" {
			r.Action = "add"
			switch {
			case len(r.Models) > 1:
				s.push("batch", r)
			case r.Model != "":
				s.modelForm(r)
			default:
				s.push("source", r)
			}
			return nil
		}
		if r.Model == "" {
			s.push("models", r)
			return nil
		}
		if _, ok := p.Models[r.Model]; !ok && r.Provider != cfg.CloudProvider {
			return fmt.Errorf("model %q is not configured", r.Model)
		}
	}
	switch r.Action {
	case "edit":
		if r.Kind == "model" {
			s.modelForm(r)
		} else {
			s.providerForm(r)
		}
	case "remove":
		if !s.catalog.Owns(r.Provider, r.Model) {
			return errors.New("no matching entry in this scope")
		}
		s.push("remove", r)
	default:
		s.push(r.Kind, r)
	}
	return nil
}

func (s *setupForm) menu() catalogMenu {
	r, cfg := s.req, s.catalog.Config
	p := cfg.Providers[r.Provider]
	cloud := r.Provider != "" && r.Provider == cfg.CloudProvider
	var m catalogMenu
	switch s.kind {
	case "providers":
		m.title = "Providers"
		for _, id := range slices.Sorted(maps.Keys(cfg.Providers)) {
			if id == cfg.CloudProvider && (s.initial || r.Action != "" && r.Action != "list" && r.Action != "show") {
				continue
			}
			provider := cfg.Providers[id]
			label := id
			if provider.Name != "" {
				label += " · " + provider.Name
			}
			if id == cfg.CloudProvider {
				label += " · read-only"
			} else if s.catalog.Project && !s.catalog.Owns(id, "") {
				label += " · inherited"
			}
			m.items = append(m.items, catalogItem{action: "provider", label: label, provider: id})
		}
		m.add("new-provider", "Add provider")
	case "provider":
		m.title = "Provider · " + r.Provider
		if p.Name != "" {
			m.details = append(m.details, p.Name)
		}
		protocol := "Responses"
		if p.WireAPI == "completions" {
			protocol = "Chat Completions"
		}
		m.details = append(m.details, "Protocol    "+protocol, "Base URL    "+p.BaseURL)
		if cloud {
			m.details = append(m.details, "Cloud · read-only")
		} else if p.APIKey != "" {
			m.details = append(m.details, "API key     ********")
		}
		m.add("models", fmt.Sprintf("Models (%d)", len(p.Models)))
		if !cloud {
			m.add("source", "Add models")
			m.add("edit", "Edit provider")
			if s.catalog.Owns(r.Provider, "") {
				m.add("remove", "Remove provider")
			}
		}
	case "models", "replace":
		m.title = "Models"
		if r.Provider != "" {
			m.title += " · " + r.Provider
		}
		if s.kind == "replace" {
			m.title = "Replace with"
		}
		for _, id := range slices.Sorted(maps.Keys(cfg.Providers)) {
			if s.kind != "replace" && r.Provider != "" && r.Provider != id {
				continue
			}
			if s.kind == "replace" && id == cfg.CloudProvider {
				continue
			}
			models := cfg.Providers[id].Models
			for _, alias := range slices.Sorted(maps.Keys(models)) {
				if s.kind == "replace" && id == r.Provider && (r.Kind == "provider" || alias == r.Model) {
					continue
				}
				label := alias
				if r.Provider == "" || s.kind == "replace" {
					label = id + " · " + alias
				}
				if name := models[alias].DisplayName; name != "" {
					label += " · " + name
				}
				if id == cfg.ModelProvider && alias == cfg.DefaultModel {
					label += " · default"
				}
				m.items = append(m.items, catalogItem{action: "model", provider: id, model: alias, label: label})
			}
		}
		if !cloud && s.kind == "models" {
			m.add("source", "Add models")
		}
		if s.kind == "replace" && len(m.items) == 0 {
			m.details = append(m.details, "No replacement available")
		}
		m.add("back", "Back")
	case "model":
		m.title = "Model · " + r.Model
		profile, found := p.Models[r.Model]
		if !found {
			m.details = []string{"Model unavailable"}
			m.add("back", "Back")
			break
		}
		m.details = []string{"Provider    " + r.Provider, "Model ID    " + cmp.Or(profile.ID, r.Model)}
		if profile.DisplayName != "" {
			m.details = append(m.details, "Name        "+profile.DisplayName)
		}
		if profile.ContextWindow != 0 {
			m.details = append(m.details, fmt.Sprintf("Context     %d", profile.ContextWindow))
		}
		if profile.MaxOutputTokens != 0 {
			m.details = append(m.details, fmt.Sprintf("Max output  %d", profile.MaxOutputTokens))
		}
		if cloud {
			m.details = append(m.details, "Cloud · read-only")
		} else {
			m.add("edit", "Edit model")
			if s.catalog.Owns(r.Provider, r.Model) {
				m.add("remove", "Remove model")
			}
		}
		m.add("back", "Back")
	case "source":
		m.title = "Add models · " + r.Provider
		m.add("fetch", "Fetch models")
		m.add("manual", "Enter model ID")
	case "provider-form", "model-form", "protocol":
		return s.formMenu()
	case "fetch":
		m.title = "Add models · " + r.Provider
		m.details = []string{"Search   " + s.search.text}
		query := strings.ToLower(s.search.text)
		var existing []catalogItem
		for _, candidate := range s.candidates {
			id := candidate.ID
			if !strings.Contains(strings.ToLower(id), query) {
				continue
			}
			if candidate.Configured {
				existing = append(existing, catalogItem{label: "[–] " + id + " · configured"})
				continue
			}
			label := "[ ] " + id
			if s.checked[id] {
				label = "[x] " + id
			}
			if candidate.Repeated {
				label += " · duplicate"
			}
			m.items = append(m.items, catalogItem{action: "toggle", label: label, model: id})
		}
		m.items = append(m.items, existing...)
	case "batch":
		m.title = "Add models · " + r.Provider
		first := s.catalog.FirstModel() && r.Default == ""
		if first {
			m.title = "Select default model"
		}
		for _, alias := range slices.Sorted(maps.Keys(r.Models)) {
			if first {
				m.items = append(m.items, catalogItem{action: "default", model: alias, label: alias})
			} else {
				m.details = append(m.details, alias)
			}
		}
		if !first {
			m.add("save", fmt.Sprintf("Add %d models", len(r.Models)))
		}
	case "remove":
		m.title = "Remove " + r.Kind + " · " + cmp.Or(r.Model, r.Provider)
		if s.catalog.RestoresGlobal(r.CatalogChange) {
			m.details = append(m.details, "Restores the global "+r.Kind)
		}
		var affected []string
		if !s.current.Cloud && s.current.Provider == r.Provider && (r.Kind == "provider" || s.current.Model == r.Model) {
			affected = append(affected, "Current session")
		}
		if cfg.ModelProvider == r.Provider && (r.Kind == "provider" || cfg.DefaultModel == r.Model) {
			affected = append(affected, "Default")
		}
		if len(affected) > 0 {
			m.details = append(m.details, strings.Join(affected, " · "))
			if r.Replacement != "" {
				m.add("save", "Replace with "+r.Replacement)
			} else {
				m.add("replace", "Replace with another model")
			}
			m.add("direct", "Remove without replacement")
		} else {
			m.add("direct", "Remove "+r.Kind)
		}
		m.add("back", "Cancel")
	}
	return m
}

func (a *app) catalogBack() {
	s := a.setup
	if s.previous != nil {
		s.catalogPage = s.previous
		s.validation = ""
		return
	}
	a.setup = nil
	if s.initial {
		a.openSetup()
		a.picker.selected = 1
	}
}

func (a *app) chooseCatalog(item catalogItem) error {
	s := a.setup
	r := s.req
	switch item.action {
	case "back":
		a.catalogBack()
	case "new-provider":
		s.providerForm(CatalogRequest{CatalogChange: setting.CatalogChange{Kind: "provider", Action: "add"}})
	case "provider":
		r.Provider = item.provider
		if s.initial {
			r.Kind, r.Action = "model", "add"
		}
		if r.Action == "list" || r.Action == "" {
			r.Action = "show"
		}
		if err := s.route(r); err != nil {
			return err
		}
		if r.Action == "fetch" {
			a.fetchModels()
		} else if r.Provider == s.catalog.Config.CloudProvider {
			a.refreshCatalogCloud()
		}
	case "model":
		if s.kind == "replace" {
			r.ReplaceProvider, r.Replacement = item.provider, item.model
			return a.saveCatalog(r)
		}
		r.Provider, r.Model = item.provider, item.model
		return s.route(r)
	case "models", "source":
		r.Kind, r.Model = "model", ""
		r.Action = "list"
		if item.action == "source" {
			r.Action = "add"
		}
		return s.route(r)
	case "edit", "remove":
		r.Action = item.action
		return s.route(r)
	case "replace":
		s.push("replace", r)
	case "direct":
		r.Replacement, r.ReplaceProvider = "", ""
		return a.saveCatalog(r)
	case "default":
		r.Default = item.model
		return a.saveCatalog(r)
	case "save":
		return a.saveCatalog(r)
	case "fetch", "manual", "save-provider":
		if s.kind == "provider-form" && item.action != "fetch" {
			var err error
			r, err = s.providerDraft()
			if err != nil {
				return err
			}
		}
		switch item.action {
		case "fetch":
			a.fetchModels()
		case "manual":
			s.modelForm(r)
		default:
			return a.saveCatalog(r)
		}
	case "toggle":
		r.Models = map[string]map[string]any{}
		for id := range s.checked {
			r.Models[id] = map[string]any{"id": id}
		}
		if len(r.Models) == 0 {
			return errors.New("select at least one model")
		}
		if s.catalog.FirstModel() && len(r.Models) > 1 && r.Default == "" {
			s.push("batch", r)
			return nil
		}
		return a.saveCatalog(r)
	default:
		return a.acceptCatalogField(item)
	}
	return nil
}

func (a *app) saveCatalog(r CatalogRequest) error {
	s := a.setup
	r.Initial = s.initial
	if err := s.catalog.Apply(a.ctx, r.CatalogChange); err != nil {
		return err
	}
	a.setup = nil
	if a.options.Catalog != nil {
		return nil
	}
	if a.conv == nil {
		next, err := a.host.Config.Reload(a.ctx, a.space.Cwd, a.space.Root)
		if err != nil {
			a.notice(fmt.Errorf("saved configuration, reload failed: %w", err))
			a.openSetup()
			return nil
		}
		a.host.Config = next
		return nil
	}
	if err := a.conv.ReloadCatalog(a.ctx, r.CatalogChange); err != nil {
		a.notice(fmt.Errorf("saved configuration, reload failed: %w", err))
		return nil
	}
	a.syncModelConfig()
	a.clearSuggestion()
	if a.modelMissing() {
		a.view.message("notice", "Choose a model with /model or add one with /provider.")
	} else if s.catalog.RestoresGlobal(r.CatalogChange) {
		a.view.message("notice", "Restored global "+r.Kind)
	} else {
		a.view.message("notice", "Saved "+r.Provider)
	}
	return nil
}
