package setting

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitialConfigurationGuards(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	t.Setenv("CLARA_CODE_MODEL_PROVIDER", "")
	t.Setenv("CLARA_CODE_ENDPOINT", "")
	t.Setenv("CLARA_CODE_PROTOCOL", "")
	t.Setenv("CLARA_CODE_API_KEY", "")
	t.Setenv("CLARA_CODE_MODEL", "")
	options := LoadOptions{Cwd: cwd, Root: cwd}
	load := func() Config {
		t.Helper()
		c, err := LoadWith(t.Context(), options)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	t.Setenv("CLARA_CODE_ENDPOINT", "https://test.invalid/v1")
	t.Setenv("CLARA_CODE_MODEL", "environment-model")
	if load().NeedsSetup() {
		t.Fatal("environment-only model triggered setup")
	}
	t.Setenv("CLARA_CODE_ENDPOINT", "")
	t.Setenv("CLARA_CODE_MODEL", "")
	initial := load()
	if !initial.NeedsSetup() {
		t.Fatal("missing configuration did not trigger setup")
	}

	project := filepath.Join(cwd, ".clara", "settings.json")
	configFile(t, project, `{"tui":{"color":"auto"}}`)
	if !load().NeedsSetup() {
		t.Fatal("project settings without a provider skipped setup")
	}
	draft := InitialConfig{ProviderID: "first", BaseURL: "https://test.invalid/v1", WireAPI: "responses", ModelID: "model"}
	if _, err := initial.SaveInitial(t.Context(), draft); err == nil {
		t.Fatal("setup saved after a project configuration appeared")
	}
	if err := os.Remove(project); err != nil {
		t.Fatal(err)
	}

	global := filepath.Join(home, "settings.json")
	const original = `{"tui":{"color":"never"}}`
	configFile(t, global, original)
	if _, err := initial.SaveInitial(t.Context(), draft); err == nil {
		t.Fatal("initial write replaced an existing configuration")
	}
	if got, err := os.ReadFile(global); err != nil || string(got) != original {
		t.Fatalf("existing configuration changed: %q, %v", got, err)
	}
}

func TestFirstRunWithUISettings(t *testing.T) {
	original := `{"tui":{"color":"never"}}`
	path := filepath.Join(t.TempDir(), "settings.json")
	t.Setenv("CLARA_CODE_HOME", filepath.Dir(path))
	configFile(t, path, original)
	c, err := LoadWith(t.Context(), LoadOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if !c.NeedsSetup() {
		t.Fatal("missing initial setup")
	}
	draft := InitialConfig{ProviderID: "a.b", BaseURL: "http://local.test/v1", WireAPI: "responses", ModelID: "a/b:c"}
	loaded, err := c.SaveInitial(t.Context(), draft)
	if err != nil || loaded.NeedsSetup() || loaded.DefaultModel != draft.ModelID || loaded.ModelProvider != draft.ProviderID || loaded.TUI.Color != "never" {
		t.Fatal("invalid result", err)
	}
	if raw, err := os.ReadFile(path); err != nil || !strings.Contains(string(raw), `"color": "never"`) {
		t.Fatal("setup changed existing settings", err)
	}
	if _, err := loaded.SaveInitial(t.Context(), draft); err == nil {
		t.Fatal("repeated setup overwrote a provider")
	}
}
