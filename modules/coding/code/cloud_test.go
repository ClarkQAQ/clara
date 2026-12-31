package coding

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/devices/code"
	"clara/internal/selected/settings/code"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/tool/subagent"
)

func cloudFixtureLogin(t *testing.T, home, address, token string) {
	t.Helper()
	state, err := json.Marshal(deviceagent.Session{Account: "account", Device: "installation", Instance: address, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, home, "cloud.json", string(state))
}

func cloudFixtureHost(t *testing.T, home, project string) (Host, Workspace) {
	t.Helper()
	t.Setenv("CLARA_CODE_HOME", home)
	for _, name := range []string{"MODEL", "MODEL_PROVIDER", "ENDPOINT", "PROTOCOL", "API_KEY", "EFFORT", "MODEL_REASONING_EFFORT", "PLAN_MODE_REASONING_EFFORT"} {
		t.Setenv("CLARA_CODE_"+name, "")
	}
	ws, err := ResolveWorkspace(project)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := setting.LoadWith(t.Context(), setting.LoadOptions{Cwd: ws.Cwd, Root: ws.Root, DeferCloud: true})
	if err != nil {
		t.Fatal(err)
	}
	return Host{Config: cfg}, ws
}

func TestCloudCatalogConversation(t *testing.T) {
	const alias = "test/model.v1:latest"
	var lists, calls, summaries atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-session" {
			t.Error("missing shared login")
		}
		switch r.URL.Path {
		case "/api/desktop/tools":
			fmt.Fprint(w, `{}`)
		case "/api/desktop/models":
			all, agent := "", ""
			if lists.Add(1) == 1 {
				all, agent = allRequestsMarker, agentMarker
			}
			fmt.Fprintf(w, `{"default_alias":%q,"models":[{"alias":%q,"all_requests_prompt":%q,"agent_prompt":%q,"context_window":128000,"max_output_tokens":16000,"compaction":{"reserve_tokens":8000,"background_tokens":0,"keep_recent_tokens":5000},"modalities":["text"],"replay_reasoning":true,"reasoning_levels":[{"level":"high","display_name":"High quality"}]}]}`, alias, alias, all, agent)
		case "/api/desktop/responses":
			var body struct {
				Model     string
				Input     json.RawMessage
				Stream    bool
				Reasoning struct{ Effort string }
				Output    int `json:"max_output_tokens"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			expected := "high"
			if strings.Contains(string(body.Input), "Test Plan fallback") {
				expected = ""
			}
			if body.Model != alias || body.Output != 16000 || body.Reasoning.Effort != expected {
				t.Errorf("model=%q output=%d effort=%q", body.Model, body.Output, body.Reasoning.Effort)
			}
			if !body.Stream {
				checkModelPrompts(t, string(body.Input), 1, 0)
				summaries.Add(1)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Earlier context."}]}]}`)
				return
			}
			if lists.Load() == 1 {
				checkModelPrompts(t, string(body.Input), 1, 1)
			} else {
				checkModelPrompts(t, string(body.Input), 0, 0)
			}
			switch request := calls.Add(1); request {
			case 1:
				w.Header().Set("Content-Type", "text/event-stream")
				responseEvent(w, "response.reasoning_summary_text.delta", map[string]any{"item_id": "rs", "delta": "Preview"})
				responseEvent(w, "response.reasoning_text.delta", map[string]any{"item_id": "rs", "delta": "Original thought"})
				sendCodeModeCall(w, "responses", `return await tools.read({path:"src/fixture.go"})`, request)
				return
			case 2:
				raw := string(body.Input)
				if pos := strings.Index(raw, "Original thought"); pos < 0 || pos > strings.Index(raw, `"type":"function_call"`) || strings.Contains(raw, "Preview") {
					t.Error("expected inline reasoning before the tool call")
				}
				if strings.Count(string(body.Input), "type fixtureMarker struct") != 1 {
					t.Error("expected one file result from the local workspace")
				}
			}
			sendResponseText(w)
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer cloud.Close()
	home, project := t.TempDir(), t.TempDir()
	cloudFixtureLogin(t, home, cloud.URL, "fixture-session")
	writeTestFile(t, project, "src/fixture.go", "type fixtureMarker struct{}\n")
	const settings = `{"model_provider":"clara-cloud","model_reasoning_effort":"high","plan_mode_reasoning_effort":"xhigh","compaction":{"keep_recent_tokens":12288}}`
	writeTestFile(t, home, "settings.json", settings)
	h, ws := cloudFixtureHost(t, home, project)
	chat, err := h.Open(t.Context(), ws, session.NewDraft(home, session.Meta{Project: ws.Root, Cwd: ws.Cwd}), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer chat.Close()
	cfg, meta := chat.CurrentConfig(), chat.Store.Meta()
	if cfg.CloudWarning == "" || meta.Effort != "high" || meta.PlanEffort != "" || !meta.PlanModelDefault || chat.ModeEffort(prompt.Plan) != "" || meta.Model != alias || chat.SupportsImages() || cfg.Models[alias].ReasoningLabels["high"] != "High quality" {
		t.Fatalf("bad initial selection %+v warning=%s", meta, cfg.CloudWarning)
	}
	if budget := chat.compactor(cfg.Models[alias]); budget.BudgetTokens != 128000 || budget.BlockingThreshold() != 120000 || budget.Policy.BackgroundTokens != 0 || budget.Policy.KeepRecentTokens != 12288 {
		t.Fatal("incorrect Cloud input budget")
	}
	child, err := chat.buildTask(t.Context(), subagent.Spec{Role: "explorer"}, nil)
	if err != nil || chat.compactor(profileOf(child.Model)).BlockingThreshold() != 120000 {
		t.Fatalf("child profile: %v", err)
	}
	_, prepared, err := child.PrepareStep(t.Context(), core.PrepareStepFunctionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkModelPrompts(t, jsonText(prepared.Messages), 1, 1)
	finish(t, chat, prompt.Execute, "Find the marker")
	finish(t, chat, prompt.Execute, "Continue")
	if calls.Load() != 3 || lists.Load() != 1 {
		t.Fatalf("responses=%d catalogs=%d", calls.Load(), lists.Load())
	}
	if err := chat.Compact(t.Context()); err != nil || summaries.Load() != 1 {
		t.Fatalf("summaries=%d err=%v", summaries.Load(), err)
	}
	if err := chat.RefreshCloud(t.Context()); err != nil || chat.CurrentConfig().CloudWarning != "" || lists.Load() != 2 {
		t.Fatal("unexpected repeat warning or catalog count", err)
	}
	finish(t, chat, prompt.Plan, "Test Plan fallback")
	if data, err := os.ReadFile(filepath.Join(home, "settings.json")); err != nil || string(data) != settings {
		t.Fatal("implicit configuration write", err)
	}
}

func TestCloudInstanceChangeAndReselection(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	var localCalls, cloudCalls atomic.Int32
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer local-key" {
			t.Error("local credentials were replaced")
		}
		body, _ := io.ReadAll(r.Body)
		checkModelPrompts(t, string(body), 1, 0)
		localCalls.Add(1)
		sendResponseText(w)
	}))
	defer local.Close()
	cloud := func(alias, token string) string {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+token {
				t.Error("wrong Cloud login")
			}
			if r.URL.Path == "/api/desktop/tools" {
				fmt.Fprint(w, `{}`)
				return
			}
			if r.URL.Path == "/api/desktop/models" {
				fmt.Fprintf(w, `{"default_alias":%q,"models":[{"alias":%q,"agent_prompt":%q,"reasoning_levels":[]}]}`, alias, alias, agentMarker)
				return
			}
			body, _ := io.ReadAll(r.Body)
			checkModelPrompts(t, string(body), 0, 1)
			if !strings.Contains(string(body), `"model":"`+alias+`"`) {
				t.Errorf("wrong alias for %s", token)
			}
			cloudCalls.Add(1)
			sendResponseText(w)
		}))
		t.Cleanup(server.Close)
		return server.URL
	}
	first := cloud("coding", "first-token")
	second := cloud("next", "second-token")
	cloudFixtureLogin(t, home, first, "first-token")
	writeTestFile(t, home, "settings.json", `{"model_provider":"clara-cloud","model":"coding"}`)
	writeTestFile(t, home, "models.json", fmt.Sprintf(`{"providers":{"clara-cloud":{"base_url":%q,"api_key":"local-key","models":{"coding":{"all_requests_prompt":%q}}}}}`, local.URL, allRequestsMarker))
	h, ws := cloudFixtureHost(t, home, project)
	c, err := h.Open(t.Context(), ws, session.NewDraft(home, session.Meta{Project: ws.Root, Cwd: ws.Cwd}), nil)
	if err != nil {
		t.Fatal(err)
	}
	finish(t, c, prompt.Execute, "local provider")
	if err := c.RefreshCloud(t.Context()); err != nil {
		t.Fatal(err)
	}
	id := c.CurrentConfig().CloudProvider
	if id != "@clara-cloud" {
		t.Fatalf("provider collision %q", id)
	}
	if err := c.ChangeSelection(t.Context(), id, "coding", "high", prompt.Execute); err == nil {
		t.Fatal("allowed unsupported reasoning level")
	}
	if err := c.ChangeSelection(t.Context(), id, "coding", "", prompt.Execute); err != nil {
		t.Fatal(err)
	}
	finish(t, c, prompt.Execute, "Cloud provider")
	sid := c.Session.ID()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	cloudFixtureLogin(t, home, second, "second-token")
	store, err := session.Open(home, sid, ws.Root)
	if err != nil {
		t.Fatal(err)
	}
	c, err = h.Open(t.Context(), ws, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Start(t.Context(), prompt.Execute, "no fallback"); err == nil || !strings.Contains(err.Error(), "coding") {
		t.Fatalf("missing model was silently replaced: %v", err)
	}
	if err := c.ChangeSelection(t.Context(), id, "next", "", prompt.Execute); err != nil {
		t.Fatal(err)
	}
	finish(t, c, prompt.Execute, "new Cloud")
	cloudFixtureLogin(t, home, first, "first-token")
	if _, err := c.Start(t.Context(), prompt.Execute, "stale"); err == nil || !strings.Contains(err.Error(), "next") {
		t.Fatalf("stale provider: %v", err)
	}
	if err := c.ChangeSelection(t.Context(), id, "coding", "", prompt.Execute); err != nil {
		t.Fatal(err)
	}
	if err := deviceagent.Invalidate(t.Context(), home, "first-token"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Start(t.Context(), prompt.Execute, "logged out"); !errors.Is(err, setting.ErrCloudLogin) {
		t.Fatalf("logout error %v", err)
	}
	if err := c.ChangeSelection(t.Context(), "clara-cloud", "coding", "", prompt.Execute); err != nil {
		t.Fatal(err)
	}
	finish(t, c, prompt.Execute, "local again")
	if cloudCalls.Load() != 2 || localCalls.Load() != 2 {
		t.Fatalf("requests local=%d Cloud=%d", localCalls.Load(), cloudCalls.Load())
	}
}

func TestLocalModelTracksCloudToolLogin(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	writeTestFile(t, home, "settings.json", `{"model_provider":"local","model":"fixture"}`)
	writeTestFile(t, home, "models.json", `{"providers":{"local":{"base_url":"http://example.invalid/v1","models":{"fixture":{}}}}}`)
	h, ws := cloudFixtureHost(t, home, project)
	c, err := h.Open(t.Context(), ws, session.NewDraft(home, session.Meta{Project: ws.Root, Cwd: ws.Cwd}), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	catalog := func(want bool) {
		t.Helper()
		if err := c.ensureModel(t.Context()); err != nil {
			t.Fatal(err)
		}
		var seen bool
		for _, item := range c.channels.Load().Tools(ws.Native, true) {
			if item.Info().Name == "clara__image__generate" {
				seen = true
			}
		}
		if seen != want || c.CurrentConfig().ModelProvider != "local" {
			t.Fatalf("image=%t, provider=%q", seen, c.CurrentConfig().ModelProvider)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/desktop/tools" || r.Header.Get("Authorization") != "Bearer login" {
			t.Error("unexpected model catalog or device request")
		}
		io.WriteString(w, `{"image":true}`)
	}))
	defer srv.Close()
	catalog(false)
	cloudFixtureLogin(t, home, srv.URL, "login")
	catalog(true)
	writeTestFile(t, home, "cloud.json", `{}`)
	catalog(false)
}
