package setting

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"clara/internal/filelock"
	"clara/pkg/appwire"
	"github.com/pelletier/go-toml/v2"
)

func selectionFixture(t *testing.T, user, project string) (Config, string, string) {
	t.Helper()
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	for _, key := range []string{"MODEL_PROVIDER", "MODEL", "ENDPOINT", "PROTOCOL", "EFFORT", "MODEL_REASONING_EFFORT", "PLAN_MODE_REASONING_EFFORT", "API_KEY"} {
		t.Setenv("CLARA_CODE_"+key, "")
	}
	userPath := filepath.Join(home, "config.toml")
	projectPath := filepath.Join(root, ".agents", "clara-code.toml")
	if user != "" {
		configFile(t, userPath, user)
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

func TestSaveSelectionPreservesUserTOMLAndPrecedence(t *testing.T) {
	body := strings.ReplaceAll("# comment\n\"runtime_mode\" = 'persistent' # old\n"+exampleConfig+"[tui]\nstatus_line = ['model']\n", "\n", "\r\n")
	project := "model_provider = 'one'\nmodel_reasoning_effort = 'high'\n"
	cfg, path, overridden := selectionFixture(t, body, project)
	sel := appwire.Selection{Provider: "two", Model: "same"}
	if err := cfg.SaveSelection(t.Context(), sel); err != nil {
		t.Fatal(err)
	}
	want := strings.NewReplacer("'persistent'", "''", "model_provider=\"one\"", "model_provider='two'", "effort=\"low\"", "effort=''", "effort=\"high\"", "effort=''").Replace(body)
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("unexpected TOML edit: %v\n%q\nwant %q", err, got, want)
	}
	if got, err := os.ReadFile(overridden); err != nil || string(got) != project {
		t.Fatal("project file changed", string(got), err)
	}
	fresh, err := LoadWith(t.Context(), cfg.Options)
	if err != nil || fresh.ModelProvider != "one" || fresh.ReasoningEffort != "high" || fresh.RuntimeMode != "" || fresh.PlanEffort != "" {
		t.Fatal("project defaults lost", err)
	}
}

func TestLegacyDisabledGroupsAreIgnored(t *testing.T) {
	const legacy = "disabled_tool_groups = 'terminal, codemode'\n"
	cfg, path, _ := selectionFixture(t, legacy+exampleConfig, legacy)
	if _, ok := cfg.Origins["disabled_tool_groups"]; ok {
		t.Fatal("removed tool group setting is still active")
	}
	if err := cfg.SaveSelection(t.Context(), appwire.Selection{Provider: "two", Model: "same"}); err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile(path); err != nil || !strings.HasPrefix(string(body), legacy) {
		t.Fatal("saving a model changed unrelated settings", err)
	}
	options := cfg.Options
	options.Overrides = []string{`disabled_tool_groups="coding"`}
	if _, err := LoadWith(t.Context(), options); err == nil || !strings.Contains(err.Error(), "unknown key disabled_tool_groups") {
		t.Fatalf("obsolete command line setting was accepted: %v", err)
	}
}

func TestSaveSelectionModelIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, project, provider, model string
	}{
		{"provider", "[model_providers.project]\nbase_url='https://local.example'\n[model_providers.project.models.same]\n", "project", "same"},
		{"model", "[model_providers.one.models.extra]\nid='team-v2'\n", "one", "extra"},
		{"alias", "[model_providers.one.models.same]\nid='team-v2'\n", "one", "same"},
		{"endpoint", "[model_providers.one]\nbase_url='https://elsewhere.example'\n", "one", "same"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, path, _ := selectionFixture(t, exampleConfig, tc.project)
			sel := appwire.Selection{Provider: tc.provider, Model: tc.model}
			if cfg.CanSaveSelection(sel) == nil || cfg.SaveSelection(t.Context(), sel) == nil {
				t.Fatal("accepted a project-dependent model")
			}
			if body, err := os.ReadFile(path); err != nil || string(body) != exampleConfig {
				t.Fatal("user config changed", err)
			}
		})
	}
}

func TestSaveCloudSelectionWritesOnlyFiveKeys(t *testing.T) {
	for _, initial := range []string{"", "# preserve\r\n[tui]\r\ncolor = 'always'", "# preserve a final comment"} {
		c, path, _ := selectionFixture(t, initial, "")
		c.CloudProvider = "clara-cloud"
		sel := appwire.Selection{Provider: c.CloudProvider, Model: "test/model:v1", Effort: "high", PlanEffort: "low", RuntimeMode: "swarm"}
		c.Providers[c.CloudProvider] = Provider{APIKey: "cloud-secret", Models: map[string]Model{sel.Model: {ID: sel.Model}}}
		if err := c.SaveSelection(t.Context(), sel); err != nil {
			t.Fatal(err)
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var next Config
		if err := toml.Unmarshal(body, &next); err != nil || next.ModelProvider != sel.Provider || next.DefaultModel != sel.Model || string(next.ReasoningEffort) != sel.Effort || string(next.PlanEffort) != sel.PlanEffort || next.RuntimeMode != sel.RuntimeMode || len(next.Providers) != 0 || strings.Contains(string(body), "secret") {
			t.Fatalf("wrong Cloud config: %q, %v", body, err)
		}
		if strings.Contains(initial, "\r\n") && (strings.Contains(strings.ReplaceAll(string(body), "\r\n", ""), "\n") || !strings.HasSuffix(string(body), "[tui]\r\ncolor = 'always'")) {
			t.Fatalf("changed line endings or table: %q", body)
		}
	}
}

func TestSaveSelectionHonorsLoaderSize(t *testing.T) {
	const header = "model='x'\nmodel_provider='clara-cloud'\nmodel_reasoning_effort=''\nplan_mode_reasoning_effort=''\nruntime_mode=''\n#"
	initial := header + strings.Repeat("x", maxConfigBytes-len(header)-1)
	c, path, _ := selectionFixture(t, initial, "")
	c.Providers[c.CloudProvider] = Provider{Models: map[string]Model{"xx": {}, "xxx": {}}}
	sel := appwire.Selection{Provider: c.CloudProvider, Model: "xx"}
	if err := c.SaveSelection(t.Context(), sel); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadWith(t.Context(), c.Options)
	if err != nil || loaded.DefaultModel != sel.Model {
		t.Fatal("loader rejected file at its exact size limit", err)
	}
	sel.Model = "xxx"
	if err := c.SaveSelection(t.Context(), sel); err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatal("unexpected result saving oversized user file", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != strings.Replace(initial, "'x'", "'xx'", 1) {
		t.Fatal("oversized edit changed the file", err)
	}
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

func TestStoredReasoningModeUpgradesWithoutRenamingModelEffort(t *testing.T) {
	body := "runtime_mode='ultra'\n" + strings.ReplaceAll(exampleConfig, "low", "ultra")
	c, _, _ := selectionFixture(t, body, "")
	if c.RuntimeMode != "swarm" || c.Models["same"].Effort != "ultra" {
		t.Fatalf("mode=%q, provider effort=%q", c.RuntimeMode, c.Models["same"].Effort)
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
	changed := exampleConfig + "id='changed'\n"
	configFile(t, path, changed)
	lock.Close()
	if err := <-done; err == nil {
		t.Fatal("selection not rechecked after lock")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != changed {
		t.Fatal("lost concurrent edit", err)
	}
	configFile(t, path, exampleConfig+"# keep\n")
	var wg sync.WaitGroup
	for _, choice := range []appwire.Selection{sel, {Provider: "one", Model: "same", Effort: "low", PlanEffort: "high"}} {
		wg.Go(func() {
			if err := c.SaveSelection(t.Context(), choice); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	body, saved, err := readUserConfig(c.Home)
	if err != nil || !strings.Contains(string(body), "# keep") {
		t.Fatal("file was damaged", err)
	}
	if saved.ModelProvider == "one" && (saved.ReasoningEffort != "low" || saved.PlanEffort != "high" || saved.RuntimeMode != "") || saved.ModelProvider == "two" && (saved.ReasoningEffort != "high" || saved.PlanEffort != "" || saved.RuntimeMode != "persistent") {
		t.Fatal("torn selection")
	}
}
