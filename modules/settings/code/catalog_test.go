package setting

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"clara/pkg/appwire"
	"clara/pkg/util/filelock"
)

func catalogFixture(t *testing.T) (string, string, func(bool) *Catalog) {
	t.Helper()
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	for _, key := range []string{"ENDPOINT", "MODEL", "MODEL_PROVIDER", "PROTOCOL", "API_KEY", "EFFORT", "MODEL_REASONING_EFFORT", "PLAN_MODE_REASONING_EFFORT"} {
		t.Setenv("CLARA_CODE_"+key, "")
	}
	return home, cwd, func(project bool) *Catalog {
		t.Helper()
		cfg, err := LoadWith(t.Context(), LoadOptions{Cwd: cwd, DeferCloud: true})
		if err != nil {
			t.Fatal(err)
		}
		c, err := cfg.OpenCatalog(t.Context(), project)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
}

func TestCatalogScopesAndConcurrentEdits(t *testing.T) {
	home, cwd, open := catalogFixture(t)
	ctx := t.Context()
	const id = "a.b/c"
	key := "secret"
	add := CatalogChange{Kind: "provider", Action: "add", Provider: id, APIKey: &key, Fields: map[string]any{"base_url": "https://test.invalid/base"}, Models: map[string]map[string]any{"a.b/c": {"id": "remote", "context_window": 8192}}}
	if err := open(false).Apply(ctx, add); err != nil {
		t.Fatal(err)
	}
	if err := open(false).Apply(ctx, add); err == nil {
		t.Fatal("duplicate provider accepted")
	}
	t.Setenv("CLARA_CODE_API_KEY", "environment-only")
	t.Setenv("CLARA_CODE_ENDPOINT", "https://env.invalid")
	change := CatalogChange{Kind: "model", Action: "edit", Provider: id, Models: map[string]map[string]any{"a.b/c": {"id": "other"}}}
	if err := open(true).Apply(ctx, change); err != nil {
		t.Fatal(err)
	}
	project := open(true)
	m := project.Config.Providers[id].Models[id]
	if m.ID != "other" || m.ContextWindow != 8192 || project.Config.Providers[id].APIKey != "secret" {
		t.Fatalf("overlay failed %+v", m)
	}
	raw, err := os.ReadFile(filepath.Join(cwd, ".clara", "models.json"))
	if err != nil || strings.Contains(string(raw), "context_window") || strings.Contains(string(raw), "api_key") || strings.Contains(string(raw), "env.invalid") {
		t.Fatal("wrote inherited settings", err)
	}
	remove := CatalogChange{Kind: "model", Action: "remove", Provider: id, Model: id}
	if !project.RestoresGlobal(remove) {
		t.Fatal("missing inheritance notice")
	}
	if err := project.Apply(ctx, remove); err != nil {
		t.Fatal(err)
	}
	if open(true).Config.Providers[id].Models[id].ID != "remote" {
		t.Fatal("failed to restore inherited mapping")
	}
	if err := open(true).Apply(ctx, remove); err == nil {
		t.Fatal("removed inherited model")
	}
	first, second, third := open(false), open(false), open(false)
	if err := first.Apply(ctx, change); err != nil {
		t.Fatal(err)
	}
	change.Models[id]["id"] = "conflicting"
	if err := second.Apply(ctx, change); err == nil || !strings.Contains(err.Error(), "manual") {
		t.Fatal("missing concurrent edit conflict", err)
	}
	change.Models[id] = map[string]any{"display_name": "Name"}
	if err := third.Apply(ctx, change); err != nil {
		t.Fatal(err)
	}
	m = open(false).Config.Providers[id].Models[id]
	if m.DisplayName != "Name" || m.ID != "other" || m.ContextWindow != 8192 {
		t.Fatal("lost unrelated edits", m)
	}
	t.Setenv("CLARA_CODE_ENDPOINT", "")
	t.Setenv("CLARA_CODE_API_KEY", "")
	if err := open(false).Apply(ctx, remove); err != nil {
		t.Fatal(err)
	}
	after := open(false).launch
	old, err := after.ForSession(ctx, appwire.Selection{Provider: id, Model: id}, false)
	if err != nil || old.Models[id].ID != "" || after.DefaultModel != "" || !after.NeedsSetup() {
		t.Fatal("removed alias revived", err)
	}
	configFile(t, filepath.Join(home, "auth.json"), `{"providers":{"a.b/c":{"api_key":"secret"}},"channels":{"search":{"api_key":"other"}}}`)
	if err := open(false).Apply(ctx, CatalogChange{Kind: "provider", Provider: id, Action: "remove"}); err != nil {
		t.Fatal(err)
	}
	auth, err := os.ReadFile(filepath.Join(home, "auth.json"))
	if err != nil || strings.Contains(string(auth), "secret") || !strings.Contains(string(auth), "other") {
		t.Fatal("wrong auth keys removed", err)
	}
}

func TestCatalogPublishRollback(t *testing.T) {
	dir := t.TempDir()
	old := []byte(`{"providers":{}}`)
	configFile(t, filepath.Join(dir, "models.json"), string(old))
	docs := configDocuments{"auth.json": {"a": 1}, "models.json": {"b": 2}, "settings.json": {"c": 3}}
	raw := map[string][]byte{"models.json": old}
	failure := errors.New("test failure")
	err := publishCatalog(t.Context(), dir, docs, raw, func(ctx context.Context, path string, snapshot, next []byte) error {
		if filepath.Base(path) == "settings.json" {
			return failure
		}
		return filelock.Replace(ctx, path, snapshot, next)
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "models.json")); err != nil || string(got) != string(old) {
		t.Fatal("old models not restored", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "auth.json")); !os.IsNotExist(err) {
		t.Fatal("partial auth file", err)
	}
	if err := publishCatalog(t.Context(), dir, docs, raw, filelock.Replace); err != nil {
		t.Fatal("retry failed", err)
	}
}

func TestProviderFetchModels(t *testing.T) {
	t.Setenv("CATALOG_TOKEN", "env-header")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v2/models" || r.Header.Get("Authorization") != "Bearer credential" || r.Header.Get("X-Org") != "org" || r.Header.Get("X-Env") != "env-header" {
			t.Error("wrong request")
		}
		switch r.URL.Query().Get("after") {
		case "":
			fmt.Fprint(w, `{"data":[{"id":"alias"},{"id":"upstream"},{"id":"new"}],"has_more":true,"last_id":"x/y"}`)
		case "x/y":
			fmt.Fprint(w, `{"data":[{"id":"new"},{"id":"last"}]}`)
		default:
			t.Errorf("invalid cursor %s", r.URL)
		}
	}))
	defer server.Close()
	p := Provider{BaseURL: server.URL + "/api/v2/", APIKey: "credential", HTTPHeaders: map[string]string{"X-Org": "org"}, EnvHTTPHeaders: map[string]string{"X-Env": "CATALOG_TOKEN"}, Models: map[string]Model{"alias": {ID: "upstream"}}}
	got, err := p.FetchModels(t.Context())
	if err != nil || !slices.Equal(got, []ModelCandidate{{ID: "alias", Configured: true}, {ID: "upstream", Configured: true}, {ID: "new", Repeated: true}, {ID: "last"}}) {
		t.Fatalf("%v %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.FetchModels(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled fetch", err)
	}
}

func TestProviderFetchFailures(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"empty", `{"data":[]}`, 200}, {"invalid", `{}`, 200}, {"missing", `{"data":[{}]}`, 200}, {"bad-json", `{"data":[]}{3}`, 200},
		{"loop", `{"data":[{"id":"x"}],"has_more":true}`, 200}, {"unsupported", "", 404}, {"timeout", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.status == 0 {
					<-r.Context().Done()
					return
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			p := Provider{BaseURL: server.URL}
			if tc.status == 0 {
				n := 50
				p.RequestTimeoutMS = &n
			}
			ids, err := p.FetchModels(t.Context())
			if len(ids) != 0 || (err == nil) != (tc.name == "empty") {
				t.Fatalf("%v %v", ids, err)
			}
		})
	}
}

func TestCatalogCloudReadOnlyAndImplicitDefault(t *testing.T) {
	home, _, open := catalogFixture(t)
	configFile(t, filepath.Join(home, "cloud.json"), `{"account_id":"account","device_id":"device","instance":"https://cloud.invalid","token":"login"}`)
	c := open(false)
	if !c.Config.UsingCloud() {
		t.Fatal("missing Cloud provider")
	}
	change := CatalogChange{Kind: "provider", Action: "add", Provider: "local", Fields: map[string]any{"base_url": "https://provider.invalid"}, Models: map[string]map[string]any{"x": {"id": "x"}}}
	if err := c.Apply(t.Context(), change); err != nil {
		t.Fatal(err)
	}
	if !open(false).Config.UsingCloud() {
		t.Fatal("adding a local provider changed Cloud selection")
	}
	configFile(t, filepath.Join(home, "models.json"), `{"providers":{"clara-cloud":{"base_url":"https://local.invalid","models":{"alias":{}}}}}`)
	c = open(false)
	if c.Config.CloudProvider != "@clara-cloud" {
		t.Fatal("assigned Cloud id", c.Config.CloudProvider)
	}
	if err := c.Apply(t.Context(), CatalogChange{Kind: "provider", Action: "edit", Provider: "clara-cloud", Fields: map[string]any{"name": "Local"}}); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"add", "edit", "remove"} {
		change.Provider, change.Action = c.Config.CloudProvider, action
		if err := open(false).Apply(t.Context(), change); err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Fatalf("virtual Cloud %s: %v", action, err)
		}
	}
	if p := open(false).Config.Providers["clara-cloud"]; p.Name != "Local" || p.BaseURL != "https://local.invalid" {
		t.Fatal("wrong provider edited")
	}
}

func TestCatalogImplicitDefaultAndMixedBatch(t *testing.T) {
	home, _, open := catalogFixture(t)
	ctx := t.Context()
	configFile(t, filepath.Join(home, "settings.json"), `{"model":"legacy","model_reasoning_effort":"low","plan_mode_reasoning_effort":"high","runtime_mode":"persistent"}`)
	configFile(t, filepath.Join(home, "models.json"), `{"providers":{"local":{"base_url":"https://local.invalid"}}}`)
	if err := open(false).Apply(ctx, CatalogChange{Kind: "provider", Action: "add", Provider: "other", Fields: map[string]any{"base_url": "https://other.invalid"}}); err != nil {
		t.Fatal(err)
	}
	c := open(false)
	if c.Config.ModelProvider != "local" || c.Config.DefaultModel != "legacy" || !c.Owns("local", "legacy") {
		t.Fatal("implicit selection lost")
	}
	if err := c.Apply(ctx, CatalogChange{Kind: "model", Action: "remove", Provider: "local", Model: "legacy"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := open(false).launch.ForSession(ctx, appwire.Selection{Provider: "local", Model: "legacy"}, false)
	if err != nil || cfg.Models["legacy"].ID != "" || cfg.DefaultModel != "" {
		t.Fatal("implicit model revived", err)
	}
	ch := CatalogChange{Kind: "model", Action: "add", Provider: "other", Models: map[string]map[string]any{"coding": {"id": "actual", "context_window": 8000}}}
	if err := open(false).Apply(ctx, ch); err != nil {
		t.Fatal(err)
	}
	ch.Models = map[string]map[string]any{"coding": {"id": "coding"}, "actual": {"id": "actual"}, "new": {"id": "new"}}
	if err := open(false).Apply(ctx, ch); err != nil {
		t.Fatal(err)
	}
	next := open(false).launch
	if len(next.Models) != 2 || next.Models["coding"].ID != "actual" || next.Models["coding"].ContextWindow != 8000 || next.Models["new"].ID != "new" ||
		next.DefaultModel != "coding" || next.ReasoningEffort != "low" || next.PlanEffort != "high" || next.RuntimeMode != "persistent" {
		t.Fatal("mixed batch overwrote settings")
	}
}
