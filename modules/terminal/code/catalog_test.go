package terminal

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clara/internal/selected/settings/code"
	"clara/pkg/tui"
)

func TestCatalogCancelFetchKeepsDraft(t *testing.T) {
	a := testApp(t)
	home := t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	cfg, err := setting.LoadWith(t.Context(), setting.LoadOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	a.host.Config = cfg
	r, err := ParseCatalog([]string{"provider", "add", "test", "--base-url", server.URL}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.openCatalog(*r, false); err != nil {
		t.Fatal(err)
	}
	key := func(code string) { a.handleSetup(tui.Key{Code: code}) }
	key("down")
	key("down")
	key("down")
	a.handleSetup(tui.Key{Code: "paste", Text: "draft-secret"})
	key("enter")
	key("enter")
	<-started
	key("escape")
	result := <-a.op
	a.op = nil
	result.catalogDone()
	s := a.setup
	if s.loading != "" || s.kind != "provider-form" || s.value("api_key") != "draft-secret" {
		t.Fatal("lost provider draft")
	}
	for _, width := range []int{100, 30, 12, 60} {
		a.view.Width = width
		view := a.pane()
		for _, line := range view.Rows {
			if strings.Contains(line, "draft-secret") || tui.Width(line) > width {
				t.Fatal("unsafe or clipped field", width)
			}
		}
	}
	key("down")
	key("enter")
	if a.setup.kind != "model-form" {
		t.Fatal("manual fallback unavailable")
	}
	key("escape")
	key("escape")
	if a.setup != nil {
		t.Fatal("did not close")
	}
	for _, name := range []string{"models.json", "settings.json", "auth.json"} {
		if _, err := os.Stat(filepath.Join(home, name)); !os.IsNotExist(err) {
			t.Fatalf("cancel wrote %s", name)
		}
	}
}

func TestCatalogWelcomeUnchanged(t *testing.T) {
	a := testApp(t)
	a.view.Color = false
	a.promptTip = "A fixed tip"
	for _, width := range []int{100, 29, 30, 100} {
		a.view.Width = width
		a.view.visibleHistory = nil
		a.view.paintWelcome("test", "中文 · gateway", "/tmp/工作目录/"+strings.Repeat("long/", 22))
		header := a.view.visibleHistory
		if width < 30 {
			if len(header) != 2 || header[0] != "Clara Code test" {
				t.Fatalf("compact banner %q", header)
			}
		} else {
			if len(header) != 7 || !strings.HasPrefix(header[0], "╭─") || !strings.Contains(header[1], ">_< Clara Code (test)") || !strings.Contains(header[3], "model:") || !strings.Contains(header[4], "directory:") {
				t.Fatalf("welcome banner %q", header)
			}
			if strings.Contains(header[3], "/model to change") != (width == 100) {
				t.Fatalf("model hint %q", header[3])
			}
		}
		for _, row := range header {
			if tui.Width(row) > width {
				t.Fatalf("banner overflow %q", row)
			}
		}
		if got := strings.Join(a.pane().Rows, "\n"); !strings.Contains(got, "A fixed tip") || strings.Contains(got, "/provider") {
			t.Fatalf("composer %q", got)
		}
	}
}

func TestCatalogFetchFallback(t *testing.T) {
	a := testApp(t)
	home := t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "unavailable", 404) }))
	defer server.Close()
	config, err := setting.LoadWith(t.Context(), setting.LoadOptions{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	a.host.Config = config
	a.submit(fmt.Sprintf("/provider add gw --base-url %s", server.URL))
	if a.setup == nil {
		t.Fatal("provider form did not open")
	}
	a.fetchModels()
	result := <-a.op
	a.op = nil
	a.stopOp()
	result.catalogDone()
	if !strings.Contains(a.setup.validation, "404") || a.setup.value("base_url") != server.URL {
		t.Fatal("fetch failure did not retain the form")
	}
}

func TestCatalogModelPages(t *testing.T) {
	a := testApp(t)
	a.view.Height = 11
	s := &setupForm{catalog: &setting.Catalog{Editor: &setting.Editor{}}}
	s.push("fetch", CatalogRequest{})
	s.checked = map[string]bool{}
	for i := range 41 {
		s.candidates = append(s.candidates, setting.ModelCandidate{ID: fmt.Sprintf("model-%02d", i)})
	}
	a.setup = s
	press := func(code string) { a.handleSetup(tui.Key{Code: code}) }
	toggle := func() { a.handleSetup(tui.Key{Code: "text", Text: " "}) }
	toggle()
	press("page-down")
	if s.selected == 0 {
		t.Fatal("page down did not move the selection")
	}
	press("page-up")
	if s.selected != 0 {
		t.Fatal("page up skipped the first model")
	}
	press("end")
	toggle()
	if got := strings.Join(a.pane().Rows, "\n"); !strings.Contains(got, "[x] model-40") {
		t.Fatal("last model inaccessible", got)
	}
	a.handleSetup(tui.Key{Code: "paste", Text: "model-00"})
	if got := strings.Join(a.pane().Rows, "\n"); !strings.Contains(got, "[x] model-00") || !strings.Contains(got, "Add (2)") {
		t.Fatal("lost selection across pages", got)
	}
}
