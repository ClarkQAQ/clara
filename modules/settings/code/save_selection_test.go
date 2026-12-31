package setting

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"clara/pkg/appwire"
	"clara/pkg/util/filelock"
)

func selectionFixture(t *testing.T, user, project string) (Config, string, string) {
	t.Helper()
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	for _, key := range []string{"MODEL_PROVIDER", "MODEL", "ENDPOINT", "PROTOCOL", "EFFORT", "MODEL_REASONING_EFFORT", "PLAN_MODE_REASONING_EFFORT", "API_KEY"} {
		t.Setenv("CLARA_CODE_"+key, "")
	}
	userPath := filepath.Join(home, "settings.json")
	projectPath := filepath.Join(root, ".clara", "settings.json")
	if user != "" {
		fixtureSettings(t, userPath, user)
	}
	if project != "" {
		configFile(t, projectPath, project)
	}
	c, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	return c, userPath, projectPath
}

func TestStageSelectionRetainsPlanFallbackOnlyForSameCloudModel(t *testing.T) {
	c, _, _ := selectionFixture(t, exampleConfig, "")
	c.CloudProvider = CloudProviderID
	c.Providers[c.CloudProvider] = Provider{Models: map[string]Model{"same": {}, "other": {}}}
	current := appwire.Selection{Provider: c.CloudProvider, Cloud: true, Model: "same", Effort: "high", PlanModelDefault: true}
	for _, tc := range []struct {
		provider, alias       string
		planMode, keepDefault bool
	}{
		{c.CloudProvider, "same", false, true},
		{c.CloudProvider, "same", true, false},
		{c.CloudProvider, "other", false, false},
		{"one", "same", false, false},
	} {
		next, err := c.StageSelection(current, tc.provider, tc.alias, "low", tc.planMode)
		if err != nil || next.Cloud != (tc.provider == c.CloudProvider) || next.PlanModelDefault != tc.keepDefault {
			t.Fatal(tc, next, err)
		}
	}
}

func TestSaveSelectionPreservesManualEditsAndProjectPrecedence(t *testing.T) {
	const project = `{"model_provider":"one","model_reasoning_effort":"high"}`
	cfg, path, override := selectionFixture(t, withFields(`"runtime_mode":"persistent","theme":"light","tui":{"color":"always"}`), project)
	configFile(t, path, withFields(`"runtime_mode":"persistent","theme":"dark","tui":{"color":"never"}`))
	if err := cfg.SaveSelection(t.Context(), appwire.Selection{Provider: "two", Model: "same"}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(override); err != nil || string(got) != project {
		t.Fatal("overwrote project", err)
	}
	fresh, err := LoadWith(t.Context(), cfg.Options)
	if err != nil || fresh.ModelProvider != "one" || fresh.ReasoningEffort != "high" || fresh.RuntimeMode != "" || fresh.PlanEffort != "" || fresh.TUI.Color != "never" || fresh.Theme != "dark" {
		t.Fatal("project or user settings lost", err)
	}
	global, err := userConfig(t.Context(), cfg.Home, nil)
	if err != nil || global.ModelProvider != "two" || global.Theme != "dark" {
		t.Fatal("failed to combine editor and terminal changes", err)
	}
}

func TestSaveSettingsConflictAndDeletion(t *testing.T) {
	cfg, path, _ := selectionFixture(t, withFields(`"tui":{"color":"always","animations":false}`), "")
	configFile(t, path, `{"model":"manual","model_provider":"one","tui":{"color":"never"}}`)
	err := cfg.saveSettings(t.Context(), map[string]any{
		"model": "requested", "model_reasoning_effort": "high",
		"tui": map[string]any{"color": "auto", "animations": true, "markdown": false},
	}, nil)
	for _, field := range []string{"model", "model_reasoning_effort", "tui.color", "tui.animations"} {
		if err == nil || !strings.Contains(err.Error(), field) {
			t.Fatal(field, err)
		}
	}
	actual, err := userConfig(t.Context(), cfg.Home, nil)
	if err != nil || actual.DefaultModel != "manual" || actual.ReasoningEffort != "" || actual.TUI.Color != "never" || actual.TUI.Animations != nil || Enabled(actual.TUI.Markdown) {
		t.Fatal("manual edits lost", err)
	}
	configFile(t, path, "{")
	if err := cfg.saveSettings(t.Context(), map[string]any{"model": "next"}, nil); err == nil {
		t.Fatal("malformed JSON replaced")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "{" {
		t.Fatal("file changed", err)
	}
}

func TestSaveSelectionModelIdentity(t *testing.T) {
	for _, tc := range []struct{ name, project, provider, model string }{
		{"provider", `{"project":{"base_url":"https://local.example","models":{"same":{}}}}`, "project", "same"},
		{"model", `{"one":{"models":{"extra":{"id":"team-v2"}}}}`, "one", "extra"},
		{"alias", `{"one":{"models":{"same":{"id":"team-v2"}}}}`, "one", "same"},
		{"endpoint", `{"one":{"base_url":"https://elsewhere.example"}}`, "one", "same"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, path, project := selectionFixture(t, exampleConfig, "")
			configFile(t, filepath.Join(filepath.Dir(project), "models.json"), `{"providers":`+tc.project+"}")
			cfg, err := LoadWith(t.Context(), cfg.Options)
			if err != nil {
				t.Fatal(err)
			}
			sel := appwire.Selection{Provider: tc.provider, Model: tc.model}
			if cfg.CanSaveSelection(sel) == nil || cfg.SaveSelection(t.Context(), sel) == nil {
				t.Fatal("accepted project-dependent selection")
			}
			if body, err := os.ReadFile(path); err != nil || string(body) != exampleConfig {
				t.Fatal("user settings changed", err)
			}
		})
	}
}

func TestSaveCloudSelectionWritesOnlyFiveKeys(t *testing.T) {
	c, path, _ := selectionFixture(t, "", "")
	c.CloudProvider = CloudProviderID
	sel := appwire.Selection{Provider: c.CloudProvider, Model: "test/model:v1", Effort: "high", PlanEffort: "low", RuntimeMode: "swarm"}
	c.Providers[c.CloudProvider] = Provider{APIKey: "secret", Models: map[string]Model{sel.Model: {ID: sel.Model}}}
	if err := c.SaveSelection(t.Context(), sel); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	var saved map[string]any
	if err != nil || json.Unmarshal(data, &saved) != nil || len(saved) != 5 || saved["model_provider"] != c.CloudProvider || saved["model"] != sel.Model || saved["runtime_mode"] != "swarm" || strings.Contains(string(data), "secret") {
		t.Fatal("invalid cloud selection", err)
	}
}

func TestSaveSelectionLocksRechecksAndCancels(t *testing.T) {
	c, path, _ := selectionFixture(t, exampleConfig, "")
	sel := appwire.Selection{Provider: "two", Model: "same", Effort: "high", RuntimeMode: "persistent"}
	lock, err := filelock.Acquire(t.Context(), filepath.Join(c.Home, "config.lock"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.SaveSelection(ctx, sel); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.SaveSelection(t.Context(), sel) }()
	configFile(t, filepath.Join(c.Home, "models.json"), `{"providers":{"two":{"base_url":"http://127.0.0.1:4321/v1","models":{"same":{"id":"changed"}}}}}`)
	lock.Close()
	if err := <-done; err == nil {
		t.Fatal("selection not rechecked after lock")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != exampleConfig {
		t.Fatal("lost concurrent edit", err)
	}
	configFile(t, filepath.Join(c.Home, "models.json"), exampleProviders)
	var wg sync.WaitGroup
	for _, choice := range []appwire.Selection{sel, {Provider: "one", Model: "same", Effort: "low", PlanEffort: "high"}} {
		wg.Go(func() {
			if err := c.SaveSelection(t.Context(), choice); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	saved, err := userConfig(t.Context(), c.Home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if saved.ModelProvider == "one" && (saved.ReasoningEffort != "low" || saved.PlanEffort != "high" || saved.RuntimeMode != "") || saved.ModelProvider == "two" && (saved.ReasoningEffort != "high" || saved.PlanEffort != "" || saved.RuntimeMode != "persistent") {
		t.Fatal("torn selection")
	}
}
