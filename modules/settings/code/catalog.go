package setting

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"clara/pkg/util/filelock"
	"clara/pkg/util/jsonmerge"
)

// Catalog separates the saved scope from environment and launch overrides.
type Catalog struct {
	*Editor
	Config    Config
	launch    Config
	inherited map[string]Provider
}

type CatalogChange struct {
	Kind, Action, Provider, Model         string
	Fields                                map[string]any
	APIKey                                *string
	Models                                map[string]map[string]any
	Default, ReplaceProvider, Replacement string
	Initial                               bool
}

func (c Config) OpenCatalog(ctx context.Context, project bool) (*Catalog, error) {
	e, err := OpenEditor(ctx, c.Home, c.Options.Cwd, project)
	if err != nil {
		return nil, err
	}
	if !project {
		auth, _, err := readObject(filepath.Join(c.Home, "auth.json"))
		if err != nil {
			return nil, err
		}
		e.base["auth.json"] = auth
	}
	cfg, err := savedConfig(ctx, e.dirs, "", nil)
	if err != nil {
		return nil, err
	}
	cfg.Home, cfg.Options = c.Home, c.Options
	cfg.includeImplicitModel()
	if !c.Options.SkipCloud {
		cfg, err = cfg.loadCloud(ctx, false)
		if err != nil {
			return nil, err
		}
	}
	catalog := &Catalog{Editor: e, Config: cfg, launch: c}
	if project {
		global, err := userConfig(ctx, c.Home, nil)
		if err != nil {
			return nil, err
		}
		global.includeImplicitModel()
		catalog.inherited = global.Providers
	}
	return catalog, nil
}

// DiscoveryProvider uses the connection for the selected scope, including
// launch credentials for that endpoint, without making them part of the edit.
func (c *Catalog) DiscoveryProvider(id string) (Provider, error) {
	if id != "" && id == c.Config.CloudProvider {
		return Provider{}, errors.New("the Clara Cloud catalog is read-only")
	}
	p, ok := c.Config.Providers[id]
	if !ok {
		return Provider{}, fmt.Errorf("provider %q is not configured", id)
	}
	effective := c.launch.Providers[id]
	origin := c.launch.Origins["model_providers."+id+".api_key"]
	if effective.BaseURL == p.BaseURL && (origin == "environment" || strings.HasPrefix(origin, "command line: ")) {
		p.APIKey = effective.APIKey
	}
	return p, nil
}

func (c *Catalog) Owns(id, alias string) bool {
	providers, _ := c.base["models.json"]["providers"].(map[string]any)
	p, ok := providers[id].(map[string]any)
	if alias == "" {
		return ok
	}
	if c.Config.Providers[id].implicitAlias == alias && c.base["settings.json"]["model"] == alias {
		return true
	}
	models, _ := p["models"].(map[string]any)
	_, ok = models[alias]
	return ok
}

func (c *Catalog) RestoresGlobal(ch CatalogChange) bool {
	if !c.Project || ch.Action != "remove" {
		return false
	}
	p, ok := c.inherited[ch.Provider]
	if ch.Kind == "provider" {
		return ok
	}
	_, ok = p.Models[ch.Model]
	return ok
}

func (c *Catalog) FirstModel() bool {
	return c.Config.NeedsSetup()
}

func (c *Catalog) Apply(ctx context.Context, change CatalogChange) error {
	lock, err := configLock(ctx, c.dir())
	if err != nil {
		return err
	}
	defer lock.Close()
	if change.Initial {
		options := c.launch.Options
		options.SkipCloud = true
		current, err := loadWith(ctx, options, c.launch.Home)
		if err != nil {
			return err
		}
		if !current.NeedsSetup() || !slices.Equal(current.Sources, c.launch.Sources) {
			return errors.New("configuration changed; restart Clara Code to load it")
		}
		if !c.Project && c.launch.userSettings != nil {
			snapshot := c.launch.userSettings
			snapshot.Lock()
			c.base["settings.json"] = snapshot.base
			snapshot.Unlock()
		}
	}
	files := []string{"models.json", "settings.json"}
	if !c.Project {
		files = append(files, "auth.json")
	}
	docs := make(configDocuments)
	raw := make(map[string][]byte)
	for _, name := range files {
		docs[name], raw[name], err = readObject(filepath.Join(c.dir(), name))
		if err != nil {
			return err
		}
	}
	current, err := stagedLayers(ctx, c.dirs, docs)
	if err != nil {
		return err
	}
	before, err := current.decode()
	if err != nil {
		return err
	}
	before.includeImplicitModel()
	if err := c.stage(ctx, change, before, docs); err != nil {
		return err
	}
	layers, err := stagedLayers(ctx, c.dirs, docs)
	if err != nil {
		return err
	}
	check, err := layers.decode()
	if err != nil {
		return err
	}
	if err := check.validate(); err != nil {
		return err
	}
	if change.Action != "remove" && check.Providers[change.Provider].BaseURL == "" {
		return errors.New("a provider base URL is required")
	}
	if change.Initial {
		if _, err := check.Factory(); err != nil {
			return err
		}
	}
	return publishCatalog(ctx, c.dir(), docs, raw, filelock.Replace)
}

func (c *Catalog) stage(ctx context.Context, ch CatalogChange, before Config, docs configDocuments) error {
	id := ch.Provider
	if strings.TrimSpace(id) == "" {
		return errors.New("provider ID is required")
	}
	if id == c.Config.CloudProvider {
		return errors.New("the Clara Cloud catalog is read-only")
	}
	p, exists := before.Providers[id]
	newProvider := ch.Kind == "provider" && ch.Action == "add"
	if newProvider && exists {
		return fmt.Errorf("provider %q already exists", id)
	}
	if !newProvider && !exists {
		return fmt.Errorf("provider %q is not configured", id)
	}
	if ch.Action != "add" && ch.Action != "edit" && ch.Action != "remove" {
		return errors.New("invalid catalog action")
	}
	edit := func(name string, fields map[string]any) error {
		_, conflicts := jsonmerge.Apply(c.base[name], docs[name], fields)
		return manualChanges(name, conflicts)
	}
	settings := map[string]any{}
	if ch.Action == "remove" {
		return c.stageRemoval(ctx, ch, before, docs)
	}
	fields := make(map[string]any)
	jsonmerge.Overlay(fields, ch.Fields)
	if ch.APIKey != nil {
		if c.Project {
			fields["api_key"] = *ch.APIKey
		} else {
			if err := edit("auth.json", providerPatch(id, map[string]any{"api_key": *ch.APIKey})); err != nil {
				return err
			}
		}
	}
	if newProvider {
		fields["models"] = map[string]any{}
	}
	if len(ch.Models) > 0 {
		models := make(map[string]any)
		var imported map[string]bool
		if ch.Action == "add" && len(ch.Models) > 1 {
			imported = p.configuredIDs()
		}
		for alias, profile := range ch.Models {
			if imported[alias] {
				continue
			}
			_, found := p.Models[alias]
			if ch.Action == "add" && found {
				return fmt.Errorf("model %q already exists", alias)
			}
			if ch.Action == "edit" && !found {
				return fmt.Errorf("model %q is not configured", alias)
			}
			if upstream, ok := profile["id"].(string); ok && strings.TrimSpace(upstream) == "" {
				return errors.New("enter a model ID")
			}
			if len(profile) > 0 || ch.Action != "edit" {
				models[alias] = profile
			}
		}
		if len(models) > 0 {
			fields["models"] = models
		}
	}
	if len(fields) > 0 {
		if err := edit("models.json", providerPatch(id, fields)); err != nil {
			return err
		}
	}
	if len(ch.Models) > 0 && c.FirstModel() {
		if ch.Default == "" {
			if len(ch.Models) != 1 {
				return errors.New("choose a default model with --default ALIAS")
			}
			for alias := range ch.Models {
				ch.Default = alias
			}
		}
		if _, ok := ch.Models[ch.Default]; !ok {
			return errors.New("choose a default from the added models")
		}
		settings["model_provider"], settings["model"] = id, ch.Default
	} else if ch.Default != "" {
		return errors.New("--default is only available when adding the first models")
	} else if newProvider && c.Config.UsingCloud() && before.ModelProvider == "" {
		settings["model_provider"] = c.Config.CloudProvider
	} else if newProvider && before.DefaultModel != "" && before.ModelProvider != "" && before.Origins["model_provider"] == "" {
		// The old default used to have exactly one possible provider.
		settings["model_provider"] = before.ModelProvider
	}
	return edit("settings.json", settings)
}

func providerPatch(id string, fields map[string]any) map[string]any {
	return map[string]any{"providers": map[string]any{id: fields}}
}

func (c *Catalog) stageRemoval(ctx context.Context, ch CatalogChange, before Config, docs configDocuments) error {
	path := []string{"providers", ch.Provider}
	if ch.Kind == "model" {
		if ch.Model == "" {
			return errors.New("choose a model to remove")
		}
		path = append(path, "models", ch.Model)
	}
	var conflicts []string
	implicit := ch.Kind == "model" && before.Providers[ch.Provider].implicitAlias == ch.Model && c.Owns(ch.Provider, ch.Model)
	if implicit {
		// Mark the catalog as explicit so a resumed session cannot revive the removed ID.
		patch := providerPatch(ch.Provider, map[string]any{"models": map[string]any{}})
		_, conflicts = jsonmerge.Apply(c.base["models.json"], docs["models.json"], patch)
		if len(conflicts) > 0 {
			return manualChanges("models.json", conflicts)
		}
	} else if !removeSetting(c.base["models.json"], docs["models.json"], path, &conflicts) {
		if len(conflicts) > 0 {
			return manualChanges("models.json", conflicts)
		}
		return errors.New("no matching entry in this scope")
	}
	if ch.Kind == "provider" && !c.Project {
		removeSetting(c.base["auth.json"], docs["auth.json"], path, &conflicts)
		if len(conflicts) > 0 {
			return manualChanges("auth.json", conflicts)
		}
	}
	layers, err := stagedLayers(ctx, c.dirs, docs)
	if err != nil {
		return err
	}
	after, err := layers.decode()
	if err != nil {
		return err
	}
	if ch.Replacement != "" {
		rid := cmp.Or(ch.ReplaceProvider, ch.Provider)
		replacement, ok := after.Providers[rid].Models[ch.Replacement]
		if !ok || after.Providers[rid].BaseURL == "" {
			return errors.New("replacement model is unavailable")
		}
		if before.ModelProvider == ch.Provider && (ch.Kind == "provider" || before.DefaultModel == ch.Model) {
			edits := map[string]any{"model_provider": rid, "model": ch.Replacement}
			if !replacement.Allows(before.ReasoningEffort) {
				edits["model_reasoning_effort"] = string(replacement.DefaultReasoningLevel)
			}
			if !replacement.Allows(before.PlanEffort) {
				edits["plan_mode_reasoning_effort"] = string(replacement.DefaultReasoningLevel)
			}
			_, conflicts = jsonmerge.Apply(c.base["settings.json"], docs["settings.json"], edits)
			return manualChanges("settings.json", conflicts)
		}
	}
	if before.ModelProvider != ch.Provider || ch.Kind == "model" && before.DefaultModel != ch.Model {
		return nil
	}
	if p, ok := after.Providers[ch.Provider]; ok {
		if _, restored := p.Models[before.DefaultModel]; restored {
			return nil
		}
	}
	for _, k := range []string{"model", "model_provider"} {
		removeSetting(c.base["settings.json"], docs["settings.json"], []string{k}, &conflicts)
	}
	return manualChanges("settings.json", conflicts)
}

// Publish only changed documents. Undo earlier writes on failure without
// overwriting subsequent manual changes.
func publishCatalog(ctx context.Context, dir string, docs configDocuments, raw map[string][]byte, replace func(context.Context, string, []byte, []byte) error) error {
	var written []string
	published := make(map[string][]byte)
	order := []string{"auth.json", "models.json", "settings.json"}
	for _, name := range order {
		next := docs[name]
		if next == nil || len(next) == 0 && raw[name] == nil {
			continue
		}
		data, err := json.MarshalIndent(next, "", "  ")
		if err != nil {
			return err
		}
		var original any
		decoder := json.NewDecoder(bytes.NewReader(raw[name]))
		decoder.UseNumber()
		if decoder.Decode(&original) == nil && reflect.DeepEqual(original, next) {
			continue
		}
		published[name] = append(data, '\n')
	}
	for _, name := range order {
		if published[name] == nil {
			continue
		}
		err := replace(ctx, filepath.Join(dir, name), raw[name], published[name])
		if err == nil {
			written = append(written, name)
			continue
		}
		err = fmt.Errorf("saving %s: %w", name, err)
		for _, prev := range slices.Backward(written) {
			path := filepath.Join(dir, prev)
			var undo error
			if raw[prev] != nil {
				undo = filelock.Replace(context.WithoutCancel(ctx), path, published[prev], raw[prev])
			} else if now, readErr := os.ReadFile(path); readErr != nil || !bytes.Equal(now, published[prev]) {
				undo = errors.New("file changed during rollback")
			} else {
				undo = os.Remove(path)
			}
			if undo != nil {
				err = errors.Join(err, fmt.Errorf("could not restore %s: %w", prev, undo))
			}
		}
		return err
	}
	return nil
}
