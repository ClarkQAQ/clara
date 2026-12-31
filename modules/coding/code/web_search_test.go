package coding

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestConfiguredWebTools(t *testing.T) {
	const sourceURL = "https://example.com/docs"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mega/search":
			if r.Method != http.MethodGet || r.URL.Query().Get("text") != "docs" {
				t.Errorf("unexpected search request: %s %s", r.Method, r.URL)
			}
			_, _ = io.WriteString(w, `{"results":[{"type":"organic","title":"Docs","url":"`+sourceURL+`"}]}`)
		case "/extract":
			if r.Method != http.MethodPost {
				t.Errorf("unexpected fetch request: %s %s", r.Method, r.URL)
			}
			_, _ = io.WriteString(w, `{"title":"Docs","markdown":"# Docs"}`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	for _, tc := range []struct {
		name   string
		search bool
		fetch  bool
	}{
		{name: "disabled"},
		{name: "search only", search: true},
		{name: "search and fetch", search: true, fetch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, cwd := t.TempDir(), t.TempDir()
			t.Setenv("CLARA_CODE_HOME", home)
			writeTestFile(t, home, "settings.json", `{"model":"demo"}`)
			writeTestFile(t, home, "models.json", `{"providers":{"fixture":{"base_url":"https://example.com"}}}`)
			if tc.search {
				writeTestFile(t, home, "tools.json", fmt.Sprintf(`{"web_search":{"provider":"openserp","base_url":%q,"fetch_enabled":%t}}`, server.URL, tc.fetch))
			}
			cfg, err := setting.LoadWith(t.Context(), setting.LoadOptions{Cwd: cwd, Root: cwd})
			if err != nil {
				t.Fatal(err)
			}
			ws, err := ResolveWorkspace(cwd)
			if err != nil {
				t.Fatal(err)
			}
			host := Host{
				Config: cfg,
				Models: func(context.Context, string) (model.LanguageModel, error) { return DemoModel{}, nil },
			}
			store := session.New(home, session.Meta{Project: ws.Root, Cwd: ws.Cwd, Model: "demo"})
			conv, err := host.Open(t.Context(), ws, store, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := conv.Close(); err != nil {
					t.Error(err)
				}
			})

			for _, mode := range []prompt.Mode{prompt.Execute, prompt.Plan} {
				prepare := conv.Call(mode).PrepareStep
				_, step, err := prepare(t.Context(), core.PrepareStepFunctionOptions{
					Messages: []model.Message{model.NewUserMessage("check web tools")},
				})
				if err != nil {
					t.Fatal(err)
				}
				var search, fetch model.AgentTool
				for _, item := range step.Tools {
					switch item.Info().Name {
					case "clara__web__search":
						search = item
					case "clara__web__fetch":
						fetch = item
					}
				}
				if (search != nil) != tc.search || (fetch != nil) != tc.fetch {
					t.Fatalf("%s: search = %t, fetch = %t; want %t, %t", mode, search != nil, fetch != nil, tc.search, tc.fetch)
				}
				if search != nil {
					result, err := search.Run(t.Context(), model.ToolCall{Name: "clara__web__search", Input: `{"query":"docs"}`})
					if err != nil || result.IsError || !strings.Contains(result.Content, sourceURL) {
						t.Fatalf("%s: search result = %+v, error = %v", mode, result, err)
					}
				}
				if fetch != nil {
					result, err := fetch.Run(t.Context(), model.ToolCall{Name: "clara__web__fetch", Input: `{"url":"` + sourceURL + `"}`})
					if err != nil || result.IsError || !strings.Contains(result.Content, "# Docs") {
						t.Fatalf("%s: fetch result = %+v, error = %v", mode, result, err)
					}
				}
			}
		})
	}
}
