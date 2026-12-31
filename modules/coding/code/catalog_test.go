package coding

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/core/prompt"
)

func TestLocalCatalogReloadAndResume(t *testing.T) {
	ctx := t.Context()
	home, cwd := t.TempDir(), t.TempDir()
	requests := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		requests <- req.Model
		sendResponseText(w)
	}))
	defer server.Close()
	writeTestFile(t, home, "settings.json", `{"model":"alias","model_reasoning_effort":"low","plan_mode_reasoning_effort":"high"}`)
	writeTestFile(t, home, "models.json", fmt.Sprintf(`{"providers":{"gateway":{"base_url":%q,"models":{"alias":{"id":"first"}}}}}`, server.URL))
	h, ws := cloudFixtureHost(t, home, cwd)
	open := func(s *session.Store) *Conversation {
		t.Helper()
		chat, err := h.Open(ctx, ws, s, nil)
		if err != nil {
			t.Fatal(err)
		}
		return chat
	}
	chat := open(session.NewDraft(home, session.Meta{Project: ws.Root, Cwd: ws.Cwd}))
	defer func() { _ = chat.Close() }()
	change := func(edit setting.CatalogChange, project bool) {
		t.Helper()
		c, err := chat.CurrentConfig().OpenCatalog(ctx, project)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Apply(ctx, edit); err != nil {
			t.Fatal(err)
		}
	}
	checkModel := func(name string) {
		t.Helper()
		finish(t, chat, prompt.Execute, "test "+name)
		if got := <-requests; got != name {
			t.Fatalf("used %q, expected %q", got, name)
		}
	}
	resume := func() {
		t.Helper()
		id := chat.Session.ID()
		if err := chat.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := session.Open(home, id, ws.Root)
		if err != nil {
			t.Fatal(err)
		}
		chat = open(s)
		if chat.Session.ID() != id || chat.Store.Meta().FirstPrompt == "" {
			t.Fatal("lost history")
		}
		if _, err := chat.Start(ctx, prompt.Execute, "missing"); err == nil || !strings.Contains(err.Error(), "/model") {
			t.Fatalf("missing selection accepted: %v", err)
		}
		if len(requests) > 0 {
			t.Fatal("sent a missing alias upstream")
		}
	}
	checkModel("first")
	original := chat.Store.Meta().Selection()
	change(setting.CatalogChange{Kind: "model", Action: "add", Provider: "gateway", Models: map[string]map[string]any{"extra": {"id": "new"}}}, false)
	change(setting.CatalogChange{Kind: "provider", Action: "add", Provider: "other", Fields: map[string]any{"base_url": server.URL}, Models: map[string]map[string]any{"alias": {"id": "other"}}}, false)
	if err := chat.RefreshCloud(ctx); err != nil {
		t.Fatal(err)
	}
	if chat.Store.Meta().Selection() != original || chat.CurrentConfig().Models["extra"].ID != "new" {
		t.Fatal("adding models changed selection or was not visible")
	}
	override := setting.CatalogChange{Kind: "model", Action: "edit", Provider: "gateway", Models: map[string]map[string]any{"alias": {"id": "second"}}}
	change(override, true)
	checkModel("second")
	remove := setting.CatalogChange{Kind: "model", Action: "remove", Provider: "gateway", Model: "alias"}
	change(remove, true)
	checkModel("first")
	change(remove, false)
	resume()
	if err := chat.ChangeSelection(ctx, "gateway", "extra", "low", prompt.Execute); err != nil {
		t.Fatal(err)
	}
	checkModel("new")
	change(setting.CatalogChange{Kind: "provider", Action: "remove", Provider: "gateway"}, false)
	resume()
	if err := chat.ChangeSelection(ctx, "other", "alias", "high", prompt.Execute); err != nil {
		t.Fatal(err)
	}
	checkModel("other")
}

func TestCatalogEditDuringTurn(t *testing.T) {
	ctx := t.Context()
	home, cwd := t.TempDir(), t.TempDir()
	seen := make(chan string, 2)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		seen <- req.Model
		if req.Model == "before" {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		sendResponseText(w)
	}))
	defer server.Close()
	writeTestFile(t, home, "settings.json", `{"model_provider":"gateway","model":"alias"}`)
	writeTestFile(t, home, "models.json", fmt.Sprintf(`{"providers":{"gateway":{"base_url":%q,"models":{"alias":{"id":"before"}}}}}`, server.URL))
	h, ws := cloudFixtureHost(t, home, cwd)
	chat, err := h.Open(ctx, ws, session.NewDraft(home, session.Meta{Project: ws.Root, Cwd: ws.Cwd}), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer chat.Close()
	run, err := chat.Start(ctx, prompt.Execute, "first")
	if err != nil {
		t.Fatal(err)
	}
	if id := <-seen; id != "before" {
		t.Fatal(id)
	}
	c, err := h.Config.OpenCatalog(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	ch := setting.CatalogChange{Kind: "model", Action: "edit", Provider: "gateway", Models: map[string]map[string]any{"alias": {"id": "after"}}}
	if err := c.Apply(ctx, ch); err != nil {
		t.Fatal(err)
	}
	if err := chat.ReloadCatalog(ctx, ch); err == nil || chat.CurrentConfig().Models["alias"].ID != "before" {
		t.Fatal("replaced an in-flight model")
	}
	close(release)
	if _, err := run.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	finish(t, chat, prompt.Execute, "second")
	if got := <-seen; got != "after" {
		t.Fatal("stale model", got)
	}
}
