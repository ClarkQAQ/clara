package setting

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func openEditor(t *testing.T, home, cwd string, project bool) *Editor {
	t.Helper()
	editor, err := OpenEditor(t.Context(), home, cwd, project)
	if err != nil {
		t.Fatal(err)
	}
	return editor
}

func TestEditorPagerLines(t *testing.T) {
	ctx := t.Context()
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	global := openEditor(t, home, cwd, false)
	const key = "tui.pager_lines"
	check := func(want int, overrides ...string) {
		t.Helper()
		cfg, err := LoadWith(ctx, LoadOptions{Cwd: cwd, SkipCloud: true, Overrides: overrides})
		if err != nil || cfg.TUI.PagerPageSize() != want {
			t.Fatalf("loaded %d, want %d: %v", cfg.TUI.PagerPageSize(), want, err)
		}
		if got, err := cfg.SavedPagerPageSize(ctx, cwd); err != nil || got != want {
			t.Fatalf("reloaded %d, want %d: %v", got, want, err)
		}
	}
	check(1000)
	for _, invalid := range []string{"0", "-1", "1.5", "true", "99999999999999999999"} {
		if err := global.Set(ctx, key, invalid); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatalf("set %s = %s: %v", key, invalid, err)
		}
	}
	if err := global.Set(ctx, key, strconv.Itoa(math.MaxInt)); err != nil {
		t.Fatal(err)
	}
	check(math.MaxInt)
	project := openEditor(t, home, cwd, true)
	if err := project.Set(ctx, key, "1"); err != nil {
		t.Fatal(err)
	}
	check(1)
	check(2540, key+"=2540")
	if err := project.Unset(ctx, key); err != nil {
		t.Fatal(err)
	}
	check(math.MaxInt)
	if err := global.Unset(ctx, key); err != nil {
		t.Fatal(err)
	}
	check(1000)
}

func TestEditorRoutesDottedKeysAndPreservesInheritance(t *testing.T) {
	ctx := t.Context()
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	global := openEditor(t, home, cwd, false)
	for _, edit := range []struct{ key, value, file string }{
		{`model_providers."a.b"`, `{"base_url":"https://example.net","models":{"fast":{}}}`, "models.json"},
		{"model_provider", "a.b", "settings.json"},
		{"model", "fast", "settings.json"},
		{"tui.keymap.composer.history_search", "alt-r", "keybindings.json"},
		{`mcp_servers."local.tools".enabled`, "false", "mcp.json"},
		{"tools.shell.timeout_seconds", "8", "tools.json"},
		{"tools.web_search", `{"provider":"openserp","base_url":"https://example.com"}`, "tools.json"},
	} {
		if err := global.Set(ctx, edit.key, edit.value); err != nil {
			t.Fatalf("set %s: %v", edit.key, err)
		}
		if _, err := os.Stat(filepath.Join(home, edit.file)); err != nil {
			t.Fatal(err)
		}
	}
	project := openEditor(t, home, cwd, true)
	if err := project.Set(ctx, "model_provider", "a.b"); err != nil {
		t.Fatal(err)
	}
	if err := project.Set(ctx, "tools.shell.timeout_seconds", "7"); err != nil {
		t.Fatal(err)
	}
	load := func(want int) {
		t.Helper()
		c, err := LoadWith(ctx, LoadOptions{Cwd: cwd, SkipCloud: true})
		if err != nil || c.Models["fast"].ID != "fast" || c.TUI.Keymap["composer"]["history_search"] != "alt-r" ||
			Enabled(c.MCP["local.tools"].Enabled) || c.Tools.Shell.TimeoutSeconds == nil || *c.Tools.Shell.TimeoutSeconds != want {
			t.Fatalf("unexpected configuration: %v", err)
		}
	}
	load(7)
	if err := project.Unset(ctx, "tools.shell.timeout_seconds"); err != nil {
		t.Fatal(err)
	}
	load(8)
	if err := global.Unset(ctx, "model_providers"); err == nil {
		t.Fatal("removed the selected provider")
	}
	if err := global.Unset(ctx, "mcp_servers"); err != nil {
		t.Fatal(err)
	}
	if _, exists, err := global.Get(`mcp_servers."local.tools"`); err != nil || exists {
		t.Fatal("server still present", err)
	}
	if _, err := OpenEditor(ctx, filepath.Join(cwd, ".clara"), cwd, true); err == nil {
		t.Fatal("project edit silently targeted global settings")
	}
}

func TestEditorValidationAndRecovery(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	path := filepath.Join(home, "settings.json")
	const original = `{"tui":{"color":"never"},"model":"test"}`
	configFile(t, path, original)
	configFile(t, filepath.Join(home, "models.json"), `{"providers":{"local":{"models":{"test":{"supported_reasoning_levels":["low"]}}}}}`)
	e := openEditor(t, home, cwd, false)
	for _, item := range []struct{ key, value string }{
		{"runtime_mode", "invalid"}, {"model_reasoning_effort", "high"}, {"tui.color", "invalid"},
		{"tui.prompt_suggestions", "no"}, {"tui.status_line", `["wrong"]`}, {"compaction.keep_recent_tokens", "-1"},
		{"tools.bash", "{}"}, {"nonexistent", "{}"}, {"tui.keymap.composer.submit", "esc"},
		{"tui..color", "never"}, {"tui.color\nmodel", "test"}, {"theme", "null"},
	} {
		if err := e.Set(t.Context(), item.key, item.value); err == nil {
			t.Fatalf("accepted %s = %s", item.key, item.value)
		}
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != original {
		t.Fatalf("invalid edits published %s: %v", got, err)
	}
	configFile(t, path, "{")
	if err := e.Set(t.Context(), "theme", "light"); err == nil {
		t.Fatal("malformed configuration overwritten")
	}
	configFile(t, path, `{"tui":{"color":"wrong"}}`)
	e = openEditor(t, home, cwd, false)
	if err := e.Set(t.Context(), "tui.color", "always"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := e.Unset(ctx, "tui.color"); !errors.Is(err, context.Canceled) {
		t.Fatal("expected cancellation", err)
	}
}

func TestEditorRechecksManualEditsAndConcurrentWriters(t *testing.T) {
	ctx := t.Context()
	home, cwd := t.TempDir(), t.TempDir()
	path := filepath.Join(home, "settings.json")
	configFile(t, path, `{"tui":{"color":"never","markdown":true},"theme":"green"}`)
	e := openEditor(t, home, cwd, false)
	configFile(t, path, `{"tui":{"color":"auto"},"theme":"blue"}`)
	if err := e.Set(ctx, "tui", `{"color":"always","markdown":false,"animations":false}`); err == nil ||
		!strings.Contains(err.Error(), "tui.color") || !strings.Contains(err.Error(), "tui.markdown") {
		t.Fatal("manual changes were not reported", err)
	}
	for key, want := range map[string]any{"tui.color": "auto", "tui.markdown": nil, "tui.animations": false, "theme": "blue"} {
		got, ok, err := e.Get(key)
		if err != nil || ok != (want != nil) || got != want {
			t.Fatalf("%s: got %v, %v: %v", key, got, ok, err)
		}
	}
	other := openEditor(t, home, cwd, false)
	if err := other.Set(ctx, "theme", "orange"); err != nil {
		t.Fatal(err)
	}
	if err := e.Unset(ctx, "theme"); err == nil {
		t.Fatal("unset ignored a conflicting edit")
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := e.Set(ctx, "tui.prompt_suggestions", "false"); err != nil {
			t.Error(err)
		}
	})
	wg.Go(func() {
		if err := other.Set(ctx, "default_plan_mode", "false"); err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
	c, err := userConfig(ctx, home, nil)
	if err != nil || Enabled(c.TUI.PromptSuggestions) || Enabled(c.DefaultPlanMode) || c.Theme != "orange" {
		t.Fatal("lost concurrent edits", err)
	}
}

func TestEditorListsSavedValuesWithoutCredentials(t *testing.T) {
	home := t.TempDir()
	for file, body := range map[string]string{
		"auth.json":     `{"providers":{"secret-auth":{"api_key":"secret-key"}}}`,
		"cloud.json":    `{"token":"secret-token"}`,
		"models.json":   `{"providers":{"a.b":{"api_key":"secret-local","http_headers":{"Authorization":"secret-header"}}}}`,
		"mcp.json":      `{"m":{"env":{"NAME":"secret-mcp"},"args":["secret-args"]}}`,
		"tools.json":    `{"channels":{"image":{"api_key":"secret-image"}}}`,
		"settings.json": `{"acp_agents":{"helper":{"env":{"KEY":"secret-acp"}}}}`,
	} {
		configFile(t, filepath.Join(home, file), body)
	}
	e := openEditor(t, home, t.TempDir(), false)
	values, err := e.List()
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(values)
	if err != nil || strings.Contains(string(b), "secret-") {
		t.Fatal("private data in config list", err)
	}
	if got, _, err := e.Get(`model_providers."a.b".api_key`); err != nil || got != "[redacted]" {
		t.Fatal("inline key not masked", err)
	}
	if err := e.Set(t.Context(), `mcp_servers.m.enabled`, "false"); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(filepath.Join(home, "mcp.json"))
	if err != nil || !strings.Contains(string(b), "secret-mcp") || strings.Contains(string(b), "[redacted]") {
		t.Fatal("redaction changed the stored configuration", err)
	}
}
