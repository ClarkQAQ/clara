package web_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"clara/ent/cloud/event"
	logrow "clara/ent/cloud/requestlog"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/subscriptions"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/settings/cloud"
	"clara/internal/testutil/toolfixture"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestWebToolsByAgentRole(t *testing.T) {
	for _, configuration := range []struct {
		name         string
		provider     string
		fetchEnabled bool
		wantSearch   bool
		wantFetch    bool
	}{
		{name: "unconfigured", fetchEnabled: true},
		{name: "search only", provider: "openserp", wantSearch: true},
		{name: "search and fetch", provider: "deepseek",
			fetchEnabled: true, wantSearch: true, wantFetch: true},
	} {
		t.Run(configuration.name, func(t *testing.T) {
			s := agenttest.New(t)
			if configuration.provider != "" {
				s.ToolChannels = toolfixture.Enable(t, s.DB, toolchannel.Channel{Kind: toolchannel.Search, Provider: configuration.provider, Endpoint: "https://example.com", FetchEnabled: configuration.fetchEnabled})
			}
			for _, mode := range []struct {
				name string
				job  turnstate.Job
			}{
				{"ordinary", turnstate.Job{Identity: turnstate.Identity{Kind: "ordinary"}}},
				{"clara", turnstate.Job{Identity: turnstate.Identity{Kind: "clara"}}},
				{"plan", turnstate.Job{Identity: turnstate.Identity{Kind: "ordinary"}, Plan: true}},
			} {
				t.Run(mode.name, func(t *testing.T) {
					mode.job.Account = "one"
					tools, _, err := s.Tools.PrepareTools(t.Context(), &mode.job)
					if err != nil {
						t.Fatal(err)
					}
					available := make(map[string]model.ToolInfo)
					for _, item := range tools {
						info := item.Info()
						available[info.Name] = info
					}
					for name, want := range map[string]bool{"clara__web__search": configuration.wantSearch, "clara__web__fetch": configuration.wantFetch} {
						info, found := available[name]
						if found != want || found && info.Effect != tool.EffectRead {
							t.Errorf("%s advertised = %t, effect = %q, want advertised = %t and read-only when present", name, found, info.Effect, want)
						}
					}
					if search, found := available["clara__web__search"]; found && strings.Contains(search.Description, "site:example.com") != (configuration.provider == "deepseek") {
						t.Error("search syntax does not match the selected provider")
					}
					if search, found := available["clara__web__search"]; found && strings.Contains(search.Description, "clara__web__fetch") != configuration.wantFetch {
						t.Errorf("search description does not match fetch availability: %q", search.Description)
					}
				})
			}
		})
	}
}

func TestWebSearchAndFetchReachAgent(t *testing.T) {
	const query = "Clara tool contract"
	const resultURL = "https://example.com/clara-tools"
	const searchSummary = "Summary from the search API."
	const pageMarkdown = "# Tool contract\n\nMarkdown from the page API."
	var searches, fetches atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer web-tool-test" {
			t.Errorf("unexpected DeepSeek request: %s %s", r.Method, r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/tools/search":
			searches.Add(1)
			var request struct {
				Query       string `json:"query"`
				Count       int    `json:"count"`
				NeedContent *bool  `json:"need_content"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Query != query || request.Count != 10 || request.NeedContent == nil || *request.NeedContent {
				t.Errorf("unexpected search request: %+v, %v", request, err)
			}
			_, _ = w.Write([]byte(`{"results":[{"title":"Clara tools","url":"` + resultURL + `","summary":"` + searchSummary + `","snippet":"Short fallback","authority":3}]}`))
		case "/v1/tools/fetch":
			fetches.Add(1)
			var request struct {
				URL string `json:"url"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.URL != resultURL {
				t.Errorf("unexpected fetch request: %+v, %v", request, err)
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"title": "Clara tools", "content": pageMarkdown})
		default:
			t.Errorf("unexpected DeepSeek path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	s := agenttest.New(t)
	s.ToolChannels = toolfixture.Enable(t, s.DB, toolchannel.Channel{Kind: toolchannel.Search, Provider: "deepseek", Endpoint: upstream.URL, Secret: "web-tool-test", FetchEnabled: true})
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "Search and read the top page", "steer")
	language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return agenttest.WebFixtureCall("clara__web__search", `{"query":" `+query+` "}`), nil
		case 2:
			return agenttest.WebFixtureCall("clara__web__fetch", `{"url":"`+resultURL+`"}`), nil
		default:
			return agenttest.ResidentTextStream("Checked the source"), nil
		}
	}}
	s.Model = language
	ctx := t.Context()
	j := agenttest.NextJob(t, s, chat.ID)
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	if searches.Load() != 1 || fetches.Load() != 1 {
		t.Fatalf("search calls = %d, fetch calls = %d", searches.Load(), fetches.Load())
	}
	if len(language.Calls) != 3 {
		t.Fatalf("expected three model requests, got %d", len(language.Calls))
	}
	if !agenttest.PromptTool(language.Calls[0], "clara__web__search") || !agenttest.PromptTool(language.Calls[0], "clara__web__fetch") {
		t.Error("conversation model did not receive both tools")
	}
	agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, language.Calls[1], "clara__web__search"), "Clara tools", resultURL, searchSummary)
	agenttest.RequirePromptText(t, agenttest.MemoryToolResult(t, language.Calls[2], "clara__web__fetch"), "Clara tools", resultURL, pageMarkdown)
	rows, err := s.DB.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindEQ("tool.call")).Order(event.ByID()).All(ctx)
	if err != nil || len(rows) != 4 {
		t.Fatalf("expected two scripts and two nested calls, got %d: %v", len(rows), err)
	}
	for i, want := range []struct{ name, label, output string }{{"clara__web__search", query, searchSummary}, {"clara__web__fetch", resultURL, pageMarkdown}} {
		input, output, err := s.Inspection.ToolCallDetails(ctx, "one", chat.ID, rows[i*2+1].ID)
		if err != nil || input.Name != want.name || input.Category != "web" || input.Label != want.label || output.Status != "completed" || !strings.Contains(output.Detail, want.output) {
			t.Errorf("unexpected %s timeline details: %+v %+v %v", want.name, input, output, err)
		}
	}
}

func TestResearcherCanSearchWeb(t *testing.T) {
	var searches atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		searches.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/mega/search" || r.URL.Query().Get("limit") != "1" {
			t.Errorf("unexpected OpenSERP request: %s %s", r.Method, r.URL)
		}
		_, _ = w.Write([]byte(`{"meta":{"engines_failed":["bing"]},"results":[{"type":"organic","title":"Search evidence","url":"https://example.com/source","snippet":"Evidence found by a researcher."},{"type":"organic","title":"Outside result limit","url":"https://example.com/outside"}]}`))
	}))
	t.Cleanup(upstream.Close)
	s := agenttest.New(t)
	s.ToolChannels = toolfixture.Enable(t, s.DB, toolchannel.Channel{Kind: toolchannel.Search, Provider: "openserp", Endpoint: upstream.URL})
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "Delegate source research", "steer")
	language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return agenttest.WebFixtureCall("clara__subagent__spawn", `{"wait":true,"name":"source_research","role":"researcher","task":"Search for evidence"}`), nil
		case 2:
			return agenttest.WebFixtureCall("clara__web__search", `{"query":"evidence","count":1}`), nil
		case 3:
			return agenttest.ResidentTextStream("Found a source"), nil
		default:
			return agenttest.ResidentTextStream("Checked the research"), nil
		}
	}}
	s.Model = language
	if err := s.Execution.Run(t.Context(), agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if searches.Load() != 1 {
		t.Fatalf("researcher search calls = %d, want 1", searches.Load())
	}
	if len(language.Calls) != 4 {
		t.Fatalf("expected four model requests, got %d", len(language.Calls))
	}
	child := language.Calls[1]
	if !agenttest.PromptTool(child, "clara__web__search") || agenttest.PromptTool(child, "clara__web__fetch") {
		t.Error("researcher tool list does not match deployment configuration")
	}
	output := agenttest.MemoryToolResult(t, language.Calls[2], "clara__web__search")
	agenttest.RequirePromptText(t, output, "Search evidence", "https://example.com/source", "Evidence found by a researcher.", "bing")
	if strings.Contains(output, "Outside result limit") {
		t.Error("researcher received results past the requested count")
	}
}

func TestWebSearchRejectsInvalidArgumentsBeforeRequest(t *testing.T) {
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	t.Cleanup(upstream.Close)
	s := agenttest.New(t)
	s.ToolChannels = toolfixture.Enable(t, s.DB, toolchannel.Channel{Kind: toolchannel.Search, Provider: "openserp", Endpoint: upstream.URL})
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "ordinary"}}
	if _, _, err := s.Tools.PrepareTools(t.Context(), &j); err != nil {
		t.Fatal(err)
	}
	available := j.Web
	if len(available) != 1 || available[0].Info().Name != "clara__web__search" {
		t.Fatal("expected only clara__web__search")
	}
	search := available[0]
	for _, test := range []struct{ name, input string }{
		{"zero count", `{"query":"fixture","count":0}`},
		{"count over maximum", `{"query":"fixture","count":51}`},
		{"query over maximum", `{"query":"` + strings.Repeat("搜", 1025) + `"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := search.Run(t.Context(), model.ToolCall{Name: "clara__web__search", Input: test.input})
			if err != nil || !result.IsError {
				t.Fatalf("expected a tool error, got %+v, %v", result, err)
			}
		})
	}
	if requests.Load() != 0 {
		t.Fatalf("invalid arguments made %d HTTP requests", requests.Load())
	}
}

func TestWebSearchLimitsFollowSelectedChannel(t *testing.T) {
	ctx := t.Context()
	s, _, _ := agenttest.TestAgentTickOwner(t)
	long := strings.Repeat("搜", 1025)
	if _, err := s.Subscriptions.PutSubscription(ctx, "one", subscriptions.TickSubscription{Target: long}); err != nil {
		t.Fatalf("topic without a search channel: %v", err)
	}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := r.URL.Query().Get("limit")
		if n := calls.Add(1); n == 1 && limit != "2" || n == 2 && limit != "51" {
			t.Errorf("unexpected result count %q", limit)
		}
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	defer upstream.Close()
	selectChannel := func(runes, results int) {
		s.ToolChannels = toolfixture.Enable(t, s.DB, toolchannel.Channel{
			Kind: toolchannel.Search, Provider: "openserp", Endpoint: upstream.URL,
			Limits: runtimesettings.ToolLimits{WebQueryRunes: runes, WebResults: results},
		})
	}
	selectChannel(2, 2)
	tools, _, err := s.Tools.PrepareTools(ctx, &turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "ordinary"}})
	if err != nil {
		t.Fatal(err)
	}
	search := agenttest.KnowledgeFixtureTool(t, tools, "clara__web__search")
	agenttest.RequirePromptText(t, search.Info().Description, "2 characters", "2 results")
	check := func(input string, wantError bool) {
		t.Helper()
		result, err := search.Run(ctx, model.ToolCall{Name: "clara__web__search", Input: input})
		if err != nil || result.IsError != wantError {
			t.Fatalf("search: %+v, %v", result, err)
		}
	}
	check(`{"query":"查询"}`, false)
	check(`{"query":"查询词"}`, true)
	check(`{"query":"查询","count":3}`, true)
	if _, err := s.Subscriptions.PutSubscription(ctx, "one", subscriptions.TickSubscription{Target: "查询词"}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("overlong topic: %v", err)
	}
	if _, err := s.Subscriptions.PutSubscription(ctx, "one", subscriptions.TickSubscription{Target: "https://example.org/updates"}); err != nil {
		t.Fatalf("URL treated as search keywords: %v", err)
	}
	selectChannel(1025, 51)
	check(`{"query":"`+long+`","count":51}`, false)
	if _, err := s.Subscriptions.PutSubscription(ctx, "one", subscriptions.TickSubscription{Target: long}); err != nil {
		t.Fatalf("topic at the selected channel's limit: %v", err)
	}
	if count, err := s.DB.RequestLog.Query().Where(logrow.KindEQ("web_search")).Count(ctx); err != nil || count != 2 || calls.Load() != 2 {
		t.Fatalf("expected two valid searches, logs=%d calls=%d err=%v", count, calls.Load(), err)
	}
}

func TestWebFetchPreservesMarkdownPastOldLimit(t *testing.T) {
	const contentLimit = 128 << 10
	page := strings.Repeat("界", contentLimit/3+1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"title": "Long page", "markdown": page})
	}))
	t.Cleanup(upstream.Close)
	s := agenttest.New(t)
	s.ToolChannels = toolfixture.Enable(t, s.DB, toolchannel.Channel{Kind: toolchannel.Search, Provider: "openserp", Endpoint: upstream.URL, FetchEnabled: true})
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "ordinary"}}
	if _, _, err := s.Tools.PrepareTools(t.Context(), &j); err != nil {
		t.Fatal(err)
	}
	for _, item := range j.Web {
		if item.Info().Name != "clara__web__fetch" {
			continue
		}
		result, err := item.Run(t.Context(), model.ToolCall{Name: "clara__web__fetch", Input: `{"url":"https://example.com"}`})
		if err != nil || result.IsError || !utf8.ValidString(result.Content) || !strings.HasSuffix(result.Content, page) {
			t.Fatalf("unexpected truncated fetch result: bytes=%d, runes=%d, tool error=%t, err=%v", len(result.Content), strings.Count(result.Content, "界"), result.IsError, err)
		}
		return
	}
	t.Fatal("clara__web__fetch is missing")
}

func TestSearchChargesPerSuccessfulRequestAndRechecksFetch(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/mega/search":
			if r.URL.Query().Get("text") == "empty" {
				w.Write([]byte(`{"results":[]}`))
			} else {
				w.Write([]byte(`{"results":[{"type":"organic","url":"https://one.example.org"},{"type":"organic","url":"https://two.example.org"}]}`))
			}
		case "/extract":
			w.Write([]byte(`{"markdown":"page"}`))
		default:
			t.Errorf("unexpected request to %s", r.URL.Path)
		}
	}))
	defer server.Close()
	s := agenttest.New(t)
	ctx := t.Context()
	agenttest.EnablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.Search, Provider: "openserp", Endpoint: server.URL, FetchEnabled: true, Price: "5", FetchPrice: "3"})
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "ordinary"}}
	items, _, err := s.Tools.PrepareTools(ctx, &j)
	if err != nil {
		t.Fatal(err)
	}
	search := agenttest.KnowledgeFixtureTool(t, items, "clara__web__search")
	fetch := agenttest.KnowledgeFixtureTool(t, items, "clara__web__fetch")
	fetchCall := model.ToolCall{Name: "clara__web__fetch", Input: `{"url":"https://one.example.org"}`}
	for _, query := range []string{"empty", "match"} {
		result, err := search.Run(ctx, model.ToolCall{Name: "clara__web__search", Input: `{"query":"` + query + `"}`})
		if err != nil || result.IsError {
			t.Fatalf("search %s: %+v, %v", query, result, err)
		}
	}
	if result, err := fetch.Run(ctx, fetchCall); err != nil || result.IsError {
		t.Fatalf("fetch: %+v, %v", result, err)
	}
	channel, err := s.ToolChannels.Resolve(ctx, "one", toolchannel.Search)
	if err != nil {
		t.Fatal(err)
	}
	channel.FetchEnabled = false
	if _, err := s.ToolChannels.Put(ctx, audit.Actor{Identity: "fixture"}, channel, nil); err != nil {
		t.Fatal(err)
	}
	if result, err := fetch.Run(ctx, fetchCall); err != nil || !result.IsError {
		t.Fatalf("disabled fetch: %+v, %v", result, err)
	}
	logs, err := s.DB.RequestLog.Query().Where(logrow.ProtocolEQ("tool")).Order(logrow.ByID()).All(ctx)
	if err != nil || len(logs) != 3 || calls.Load() != 3 {
		t.Fatalf("requests = %d, logs = %v, %v", calls.Load(), logs, err)
	}
	for i, want := range []string{"0", "0.005", "0.003"} {
		if logs[i].Amount == nil || *logs[i].Amount != want {
			t.Fatalf("request %d: %+v", i, logs[i])
		}
	}
}
