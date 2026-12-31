package terminal

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"clara/internal/selected/settings/code"
	"clara/pkg/tui"
)

var errProviderURL = errors.New("enter an HTTP(S) base URL without credentials")

func (s *setupForm) field(key, value string) {
	e := &editor{}
	e.replace(value)
	s.fields[key] = e
}

func (s *setupForm) value(key string) string {
	return strings.TrimSpace(s.fields[key].text)
}

func (s *setupForm) providerForm(r CatalogRequest) {
	s.push("provider-form", r)
	p := s.catalog.Config.Providers[r.Provider]
	if r.Action == "add" {
		p = setting.Provider{}
	}
	s.fields = map[string]*editor{}
	s.field("provider_id", r.Provider)
	s.field("name", p.Name)
	s.field("base_url", p.BaseURL)
	s.field("wire_api", cmp.Or(p.WireAPI, "responses"))
	s.field("api_key", "")
	if r.APIKey != nil {
		s.field("api_key", *r.APIKey)
		s.keyChanged = true
	}
	for k, v := range r.Fields {
		s.field(k, fmt.Sprint(v))
	}
}

func (s *setupForm) modelForm(r CatalogRequest) {
	s.push("model-form", r)
	m := s.catalog.Config.Providers[r.Provider].Models[r.Model]
	if r.Action == "add" {
		m = setting.Model{}
	}
	s.fields = map[string]*editor{}
	s.field("id", cmp.Or(m.ID, r.Model))
	s.field("alias", r.Model)
	s.field("display_name", m.DisplayName)
	for key, n := range map[string]int64{"context_window": m.ContextWindow, "max_output_tokens": m.MaxOutputTokens} {
		value := ""
		if n > 0 {
			value = strconv.FormatInt(n, 10)
		}
		s.field(key, value)
	}
	for key, value := range r.Profile {
		s.field(key, fmt.Sprint(value))
	}
}

func (s *setupForm) formMenu() catalogMenu {
	var m catalogMenu
	r := s.req
	switch s.kind {
	case "protocol":
		m.title = "API protocol"
		m.add("responses", "Responses")
		m.add("completions", "Chat Completions")
	case "provider-form":
		if r.Action == "add" {
			m.title = "Add provider"
			m.add("provider_id", "Provider ID")
		} else {
			m.title = "Edit provider · " + r.Provider
			m.add("name", "Name")
		}
		m.add("wire_api", "Protocol")
		m.add("base_url", "Base URL")
		m.add("api_key", "API key")
		if r.Action == "add" {
			m.add("fetch", "Fetch models")
			m.add("manual", "Enter model ID")
		}
		if !s.initial {
			m.add("save-provider", "Save provider")
		}
	case "model-form":
		m.title = "Add model · " + r.Provider
		if r.Action == "edit" {
			m.title = "Edit model · " + r.Model
		}
		m.add("id", "Model ID")
		if r.Action != "edit" {
			m.add("alias", "Alias")
		}
		m.add("display_name", "Name")
		if s.advanced {
			m.add("advanced", "▾ Model parameters")
			m.add("context_window", "Context window")
			m.add("max_output_tokens", "Max output")
		} else {
			m.add("advanced", "▸ Model parameters")
		}
		m.add("save-model", "Save model")
	}
	return m
}

func (s *setupForm) providerDraft() (CatalogRequest, error) {
	r := s.req
	r.Provider = s.value("provider_id")
	if r.Provider == "" {
		return r, errors.New("enter a provider ID")
	}
	if !setting.ValidBaseURL(s.value("base_url")) {
		return r, errProviderURL
	}
	p, exists := s.catalog.Config.Providers[r.Provider]
	if r.Action == "add" && exists {
		return r, errors.New("provider ID already exists")
	}
	r.Fields = map[string]any{}
	for key, prior := range map[string]string{"name": p.Name, "wire_api": cmp.Or(p.WireAPI, "responses"), "base_url": p.BaseURL} {
		if value := s.value(key); value != prior || key == "wire_api" && !exists {
			r.Fields[key] = value
		}
	}
	if s.keyChanged {
		key := s.value("api_key")
		r.APIKey = &key
	}
	return r, nil
}

func (s *setupForm) modelDraft() (CatalogRequest, error) {
	r := s.req
	id := s.value("id")
	if id == "" {
		return r, errors.New("enter a model ID")
	}
	alias := cmp.Or(s.value("alias"), id)
	m := s.catalog.Config.Providers[r.Provider].Models[alias]
	fields := map[string]any{}
	if r.Action == "add" || id != cmp.Or(m.ID, alias) {
		fields["id"] = id
	}
	if name := s.value("display_name"); name != m.DisplayName {
		fields["display_name"] = name
	}
	for key, prior := range map[string]int64{"context_window": m.ContextWindow, "max_output_tokens": m.MaxOutputTokens} {
		n, err := parseModelTokens(s.value(key))
		if err != nil {
			return r, err
		}
		if n != prior {
			fields[key] = n
		}
	}
	r.Models = map[string]map[string]any{alias: fields}
	return r, nil
}

func parseModelTokens(value string) (int64, error) {
	if value == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n <= 0 {
		return 0, errors.New("enter a positive token count or leave this blank")
	}
	return n, nil
}

func (a *app) acceptCatalogField(item catalogItem) error {
	s := a.setup
	switch item.action {
	case "provider_id":
		if s.value("provider_id") == "" {
			return errors.New("enter a provider ID")
		}
	case "wire_api":
		protocol := s.value("wire_api")
		s.push("protocol", s.req)
		if protocol == "completions" {
			s.selected = 1
		}
		return nil
	case "responses", "completions":
		a.catalogBack()
		s.field("wire_api", item.action)
	case "base_url":
		if !setting.ValidBaseURL(s.value("base_url")) {
			return errProviderURL
		}
	case "id":
		if s.value("id") == "" {
			return errors.New("enter a model ID")
		}
	case "advanced":
		s.advanced = !s.advanced
		if !s.advanced {
			return nil
		}
	case "context_window", "max_output_tokens":
		if _, err := parseModelTokens(s.value(item.action)); err != nil {
			return err
		}
	case "save-model":
		r, err := s.modelDraft()
		if err != nil {
			return err
		}
		return a.saveCatalog(r)
	}
	s.selected++
	return nil
}

func (a *app) fetchModels() {
	s := a.setup
	r := s.req
	var p setting.Provider
	if s.kind == "provider-form" {
		var err error
		r, err = s.providerDraft()
		if err != nil {
			s.validation = err.Error()
			return
		}
		p = setting.Provider{BaseURL: s.value("base_url"), WireAPI: s.value("wire_api"), APIKey: s.value("api_key")}
	} else {
		var err error
		p, err = s.catalog.DiscoveryProvider(r.Provider)
		if err != nil {
			s.validation = err.Error()
			return
		}
	}
	s.loading = "Fetching models"
	a.operation(s.loading, func(ctx context.Context) operationResult {
		ids, err := p.FetchModels(ctx)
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
			if !slices.ContainsFunc(ids, func(m setting.ModelCandidate) bool { return !m.Configured }) {
				s.validation = "No new models"
				return
			}
			s.push("fetch", r)
			s.candidates = ids
			s.checked = map[string]bool{}
		}}
	})
}

func menuRow(text string, selected bool) tui.BoxRow {
	if selected {
		return tui.BoxRow{Text: "❯ " + text, Style: tui.Accent}
	}
	return tui.BoxRow{Text: "  " + text}
}

func (s *setupForm) layout(p *painter, hints func(string) string) tui.Layout {
	m := s.menu()
	help := "↑/↓ Select   Enter Continue   Esc Back"
	if s.kind == "fetch" {
		help = fmt.Sprintf("↑/↓ Move   Space Toggle   Enter Add (%d)   Esc Back", len(s.checked))
	}
	if s.switchable() {
		help = "Tab Scope   " + help
	}
	if p.Width < tui.Width(help) {
		help = "↑/↓ Move  Enter  Esc Back"
		if s.kind == "fetch" {
			help = fmt.Sprintf("Space Toggle  Enter Add (%d)", len(s.checked))
		}
		if s.switchable() {
			help = "Tab Scope  Enter  Esc Back"
		}
	}
	if s.loading != "" {
		help = s.loading + "…   Esc Cancel"
	}
	box := tui.Box{Title: m.title, Help: hints(help)}
	if s.validation != "" {
		first, size := utf8.DecodeRuneInString(s.validation)
		box.Error = string(unicode.ToUpper(first)) + s.validation[size:]
	}
	if !s.switchable() && s.catalog.Project {
		box.Title += " · Project"
	}
	if s.switchable() {
		scope := "[Global]   Project"
		if s.catalog.Project {
			scope = "Global   [Project]"
		}
		box.Rows = append(box.Rows, tui.BoxRow{Text: scope, Style: tui.Dim})
	}
	for _, detail := range m.details {
		for _, line := range tui.Wrap(strings.ReplaceAll(tui.Clean(detail), "\n", " "), p.BoxWidth()) {
			box.Rows = append(box.Rows, tui.BoxRow{Text: line.Text, Style: tui.Dim})
		}
	}
	if len(m.details) > 0 && len(m.items) > 0 && p.ContentHeight() > len(box.Rows)+len(m.items)+3 {
		box.Rows = append(box.Rows, tui.BoxRow{})
	}
	for i, item := range m.items {
		if (item.action == "fetch" && s.kind == "provider-form" || item.action == "save-model") && p.ContentHeight() > len(m.items)+4 {
			box.Rows = append(box.Rows, tui.BoxRow{})
		}
		active := i == s.selected
		if active {
			box.Focus = len(box.Rows)
		}
		row := menuRow(tui.SingleLine(item.label), active)
		if field := s.fields[item.action]; field != nil {
			label := row.Text
			if p.BoxWidth() < 22 {
				label = tui.Truncate(label, max(2, p.BoxWidth()/2))
			}
			prefix := label + strings.Repeat(" ", max(1, min(18, p.BoxWidth()/2)-tui.Width(label)))
			text, at := field.text, field.at
			switch item.action {
			case "api_key":
				at = utf8.RuneCountInString(text[:at])
				text = strings.Repeat("*", utf8.RuneCountInString(text))
				if !s.keyChanged && s.catalog.Config.Providers[s.req.Provider].APIKey != "" {
					text = "********"
				}
			case "wire_api":
				if text == "completions" {
					text = "Chat Completions"
				} else {
					text = "Responses"
				}
			}
			if active && item.action != "wire_api" && s.loading == "" {
				rows, cursor := tui.InputRows(text, at, max(1, p.BoxWidth()-tui.Width(prefix)), 1)
				text = rows[0].Text
				box.Cursor = &tui.Cursor{Row: len(box.Rows), Column: tui.Width(prefix) + cursor.Column}
			}
			row.Text = prefix + text
		}
		box.Rows = append(box.Rows, row)
	}
	return p.InfoBox(box)
}

func (s *setupForm) switchable() bool {
	return s.catalog.HasProject && s.previous == nil && s.kind != "protocol" && s.kind != "fetch"
}

func (a *app) handleSetup(input tui.Key) bool {
	s := a.setup
	input = a.bindKey(input)
	if s.loading != "" {
		if input.Code == "escape" || input.Code == "ctrl-c" {
			s.cancelled = true
			a.stopOp()
		}
		return false
	}
	s.validation = ""
	m := s.menu()
	var item catalogItem
	if len(m.items) > 0 {
		s.selected = min(s.selected, len(m.items)-1)
		item = m.items[s.selected]
	}
	if input.Code == "paste" {
		input.Text = tui.SingleLine(input.Text)
	}
	switch input.Code {
	case "ctrl-c":
		a.setup = nil
		return a.conv == nil
	case "escape":
		a.catalogBack()
	case "tab":
		if s.switchable() {
			r := s.root
			r.Project = !s.catalog.Project
			if err := a.openCatalog(r, s.initial); err != nil {
				s.validation = err.Error()
			}
		}
	case "up", "backtab":
		s.selected = max(0, s.selected-1)
	case "down":
		s.selected = min(max(0, len(m.items)-1), s.selected+1)
	case "page-up", "page-down":
		delta := max(1, a.view.ContentHeight()-5)
		if input.Code == "page-up" {
			delta = -delta
		}
		s.selected = max(0, min(len(m.items)-1, s.selected+delta))
	case "enter":
		if item.action != "" || s.kind == "fetch" && len(s.checked) > 0 {
			if s.kind == "fetch" {
				item.action = "toggle"
			}
			if err := a.chooseCatalog(item); err != nil {
				s.validation = a.host.Config.Redact(err.Error())
			}
		}
	default:
		if s.kind == "fetch" {
			if input.Code == "home" {
				s.selected = 0
			} else if input.Code == "end" {
				s.selected = max(0, len(m.items)-1)
			} else if input.Code == "text" && input.Text == " " {
				if item.model != "" {
					if s.checked[item.model] {
						delete(s.checked, item.model)
					} else {
						s.checked[item.model] = true
					}
				}
			} else if input.Code != "newline" && s.search.key(input) {
				s.selected = 0
			}
		} else if field := s.fields[item.action]; field != nil && item.action != "wire_api" && input.Code != "newline" {
			old := field.text
			if field.key(input) && item.action == "api_key" && (field.text != old || input.Code == "ctrl-u" || input.Code == "backspace" || input.Code == "delete") {
				s.keyChanged = true
			}
		} else if input.Code == "home" {
			s.selected = 0
		} else if input.Code == "end" {
			s.selected = max(0, len(m.items)-1)
		}
	}
	return false
}
