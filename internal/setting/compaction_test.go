package setting

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clara/pkg/core/prompt"
)

func TestCompactionLayersAndModelOverrides(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	fixtureSettings(t, filepath.Join(home, "settings.json"), withFields(`"compaction":{"reserve_tokens":8192,"background_tokens":4096,"keep_recent_tokens":2000}`))
	project := filepath.Join(root, ".clara/settings.json")
	configFile(t, project, `{"compaction":{"reserve_tokens":10000,"keep_recent_tokens":2500}}`)
	providers := filepath.Join(root, ".clara/models.json")
	configFile(t, providers, `{"providers":{"one":{"models":{"same":{"compaction":{"background_tokens":0,"reserve_tokens":0}}}}}}`)
	t.Setenv("CLARA_CODE_COMPACTION_RESERVE_TOKENS", "12000")
	t.Setenv("CLARA_CODE_COMPACTION_BACKGROUND_TOKENS", "2048")
	options := LoadOptions{Cwd: root, Root: root, Overrides: []string{"compaction.reserve_tokens=16384"}}
	cfg, err := LoadWith(t.Context(), options)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.CompactionPolicy(cfg.Models["same"]); got != (prompt.CompactionPolicy{KeepRecentTokens: 2500}) {
		t.Fatalf("per-model overrides %+v", got)
	}
	cfg, err = cfg.SelectProvider("two")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.CompactionPolicy(cfg.Models["same"]); got != (prompt.CompactionPolicy{ReserveTokens: 16384, BackgroundTokens: 2048, KeepRecentTokens: 2500}) {
		t.Fatalf("layered configuration %+v", got)
	}
	configFile(t, project, "{}")
	configFile(t, providers, "{}")
	options.Overrides = nil
	cfg, err = LoadWith(t.Context(), options)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.CompactionPolicy(cfg.Models["same"]); got != (prompt.CompactionPolicy{ReserveTokens: 12000, BackgroundTokens: 2048, KeepRecentTokens: 2000}) {
		t.Fatalf("inheritance after reset %+v", got)
	}
}

func TestCompactionValidation(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	fixtureSettings(t, filepath.Join(home, "settings.json"), exampleConfig)
	for _, field := range []string{"reserve_tokens", "background_tokens", "keep_recent_tokens"} {
		for _, prefix := range []string{"compaction.", "model_providers.one.models.same.compaction."} {
			key := prefix + field
			_, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root, Overrides: []string{key + "=-1"}})
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatal("missing compaction diagnostic", key, err)
			}
		}
		env := "CLARA_CODE_COMPACTION_" + strings.ToUpper(field)
		t.Setenv(env, "bad")
		if _, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root}); err == nil || !strings.Contains(err.Error(), env) {
			t.Fatal("missing environment diagnostic", err)
		}
		t.Setenv(env, "")
	}
}

func TestRemovedContextBytesReportsMigration(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	path := filepath.Join(home, "settings.json")
	configFile(t, path, `{"context_bytes":0}`)
	if _, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root}); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "was removed") {
		t.Fatal("missing configuration migration diagnostic", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLARA_CODE_CONTEXT_BYTES", "0")
	if _, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root}); err == nil || !strings.Contains(err.Error(), "compaction") {
		t.Fatal("removed environment setting silently accepted", err)
	}
}
