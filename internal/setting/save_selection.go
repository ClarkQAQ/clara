package setting

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/util/filelock"
	"clara/pkg/util/jsonmerge"
)

type settingsSnapshot struct {
	sync.Mutex
	base map[string]any
}

func userConfig(ctx context.Context, home string, settings map[string]any) (Config, error) {
	return savedConfig(ctx, []string{home}, "settings.json", settings)
}

// CanSaveSelection checks the user file independently of project and launch overrides.
func (c Config) CanSaveSelection(sel appwire.Selection) error {
	user, err := userConfig(context.Background(), c.Home, nil)
	if err != nil {
		return err
	}
	return c.checkSelection(user, sel)
}

func (c Config) checkSelection(user Config, sel appwire.Selection) error {
	provider, ok := c.Providers[sel.Provider]
	if !ok || sel.Provider == "" {
		return errors.New("no user provider")
	}
	profile, ok := provider.Models[sel.Model]
	if !ok || !core.ValidRuntime(sel.RuntimeMode) || !profile.Allows(model.ReasoningEffort(sel.Effort)) || !profile.Allows(model.ReasoningEffort(sel.PlanEffort)) {
		return errors.New("model or reasoning setting is unavailable")
	}

	local, exists := user.Providers[sel.Provider]
	if sel.Provider == c.CloudProvider {
		if exists {
			return errors.New("a local provider now uses the Cloud provider ID")
		}
		return nil
	}
	if !exists || local.BaseURL == "" || strings.TrimSuffix(local.BaseURL, "/") != strings.TrimSuffix(provider.BaseURL, "/") {
		return errors.New("provider needs project or launch settings")
	}
	saved, declared := local.Models[sel.Model]
	userDefault := sel.Model == user.DefaultModel && (sel.Provider == user.ModelProvider || user.ModelProvider == "" && len(user.Providers) == 1)
	if !declared && !userDefault {
		return errors.New("model needs project or launch settings")
	}
	if cmp.Or(saved.ID, sel.Model) != cmp.Or(profile.ID, sel.Model) {
		return errors.New("user configuration maps this model to another ID")
	}
	if !saved.Allows(model.ReasoningEffort(sel.Effort)) || !saved.Allows(model.ReasoningEffort(sel.PlanEffort)) {
		return errors.New("reasoning level needs project or launch settings")
	}
	return nil
}

func (c Config) SaveSelection(ctx context.Context, sel appwire.Selection) error {
	return c.saveSettings(ctx, map[string]any{
		"model_provider": sel.Provider, "model": sel.Model, "model_reasoning_effort": sel.Effort,
		"plan_mode_reasoning_effort": sel.PlanEffort, "runtime_mode": sel.RuntimeMode,
	}, &sel)
}

func configLock(ctx context.Context, home string) (*os.File, error) {
	if err := os.MkdirAll(home, 0700); err != nil {
		return nil, err
	}
	return filelock.Acquire(ctx, filepath.Join(home, "config.lock"))
}

func writeJSON(ctx context.Context, path string, old []byte, next any) error {
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	return filelock.Replace(ctx, path, old, append(data, '\n'))
}

func (c Config) saveSettings(ctx context.Context, edits map[string]any, selection *appwire.Selection) error {
	lock, err := configLock(ctx, c.Home)
	if err != nil {
		return err
	}
	defer lock.Close()
	if selection != nil {
		user, err := userConfig(ctx, c.Home, nil)
		if err != nil {
			return err
		}
		if err := c.checkSelection(user, *selection); err != nil {
			return err
		}
	}
	path := filepath.Join(c.Home, "settings.json")
	current, body, err := readObject(path)
	if err != nil {
		return err
	}
	snapshot := c.userSettings
	if snapshot == nil {
		snapshot = &settingsSnapshot{}
	}
	snapshot.Lock()
	defer snapshot.Unlock()
	changed, conflicts := jsonmerge.Apply(snapshot.base, current, edits)
	if changed {
		if err := publishConfig(ctx, []string{c.Home}, "settings.json", body, current); err != nil {
			return err
		}
	}
	snapshot.base = current
	return manualChanges("settings.json", conflicts)
}

func manualChanges(name string, conflicts []string) error {
	if len(conflicts) == 0 {
		return nil
	}
	return fmt.Errorf("kept manual %s changes to %s", name, strings.Join(conflicts, ", "))
}

func publishConfig(ctx context.Context, dirs []string, name string, body []byte, current map[string]any) error {
	check, err := savedConfig(ctx, dirs, name, current)
	if err != nil {
		return err
	}
	if err := check.validate(); err != nil {
		return err
	}
	return writeJSON(ctx, filepath.Join(dirs[len(dirs)-1], name), body, current)
}

// StageSelection resolves a direct /model change without publishing it before confirmation.
func (c Config) StageSelection(meta appwire.Selection, provider, name, effort string, planMode bool) (appwire.Selection, error) {
	if provider != "" && len(c.Providers) > 0 {
		var err error
		c, err = c.SelectProvider(provider)
		if err != nil {
			return meta, err
		}
	}
	profile, ok := c.Models[name]
	if !ok {
		return meta, errors.New("model is not configured")
	}
	special := core.UsesHighestEffort(effort)
	if !special && !profile.Allows(model.ReasoningEffort(effort)) {
		return meta, errors.New("reasoning effort is not supported by this model")
	}
	cloud := c.UsingCloud()
	if planMode && !special || meta.Model != name || meta.Provider != c.ModelProvider || meta.Cloud != cloud {
		meta.PlanModelDefault = false
	}
	meta.Provider, meta.Model, meta.Cloud = c.ModelProvider, name, cloud
	if !profile.Allows(model.ReasoningEffort(meta.Effort)) {
		meta.Effort = string(profile.Effort)
	}
	if !profile.Allows(model.ReasoningEffort(meta.PlanEffort)) {
		meta.PlanEffort = string(c.PlanEffort)
		if !profile.Allows(c.PlanEffort) {
			meta.PlanEffort = string(profile.Effort)
		}
	}
	if special {
		meta.RuntimeMode = effort
		return meta, nil
	}
	meta.RuntimeMode = ""
	if planMode {
		meta.PlanEffort = effort
	} else {
		meta.Effort = effort
	}
	return meta, nil
}
