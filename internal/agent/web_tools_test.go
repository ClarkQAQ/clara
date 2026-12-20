package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"clara/internal/audit"
	"clara/internal/db/ent/event"
	logrow "clara/internal/db/ent/requestlog"
	"clara/internal/runtimesettings"
	"clara/internal/testutil/toolfixture"
	"clara/internal/toolchannel"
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
			s := testService(t)
			if configuration.provider != "" {
				s.ToolChannels = toolfixture.Enable(t, s.DB, toolchannel.Channel{Kind: toolchannel.Search, Provider: configuration.provider, Endpoint: "https://example.com", FetchEnabled: configuration.fetchEnabled})
			}
			for _, mode := range []struct {
				name string
				job  job
			}{
				{"ordinary", job{kind: "ordinary"}},
				{"clara", job{kind: "clara"}},
				{"plan", job{kind: "ordinary", plan: true}},
			} {
				t.Run(mode.name, func(t *testing.T) {
					mode.job.account = "one"
					tools, _, err := s.prepareTools(t.Context(), &mode.job)
					if err != nil {
						t.Fatal(err)
					}
					available := make(map[string]model.ToolInfo)
					for _, item := range tools {
						info := item.Info()
						available[info.Name] = info
					}
					for name, want := range map[string]bool{"web_search": configuration.wantSearch, "web_fetch": configuration.wantFetch} {
						info, found := available[name]
						if found != want || found && info.Effect != tool.EffectRead {
							t.Errorf("%s advertised = %t, effect = %q, want advertised = %t and read-only when present", name, found, info.Effect, want)
						}
					}
					if search, found := available["web_search"]; found && strings.Contains(search.Description, "site:example.com") != (configuration.provider == "deepseek") {
						t.Error("search syntax does not match the selected provider")
					}
					if search, found := available["web_search"]; found && strings.Contains(search.Description, "web_fetch") != configuration.wantFetch {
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
	s := testService(t)
	s.ToolChannels = toolfixture.Enable(t, s.DB, toolchannel.Channel{Kind: toolchannel.Search, Provider: "deepseek", Endpoint: upstream.URL, Secret: "web-tool-test", FetchEnabled: true})
	chat := ordinaryTest(t, s)
	submitTest(t, s, chat.ID, "Search and read the top page", "steer")
	language := &capturedPromptModel{reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return webFixtureCall("web_search", `{"query":" `+query+` "}`), nil
		case 2:
			return webFixtureCall("web_fetch", `{"url":"`+resultURL+`"}`), nil
		default:
			return residentTextStream("Checked the source"), nil
		}
	}}
	s.Model = language
	ctx := t.Context()
	j := nextJob(t, s, chat.ID)
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	if searches.Load() != 1 || fetches.Load() != 1 {
		t.Fatalf("search calls = %d, fetch calls = %d", searches.Load(), fetches.Load())
	}
	if len(language.calls) != 3 {
		t.Fatalf("expected three model requests, got %d", len(language.calls))
	}
	if !promptTool(language.calls[0], "web_search") || !promptTool(language.calls[0], "web_fetch") {
		t.Error("conversation model did not receive both tools")
	}
	requirePromptText(t, memoryToolResult(t, language.calls[1], "web_search"), "Clara tools", resultURL, searchSummary)
	requirePromptText(t, memoryToolResult(t, language.calls[2], "web_fetch"), "Clara tools", resultURL, pageMarkdown)
	rows, err := s.DB.Event.Query().Where(event.TurnIDEQ(j.turn), event.KindEQ("tool.call")).Order(event.ByID()).All(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("expected two tool calls, got %d: %v", len(rows), err)
	}
	for i, want := range []struct{ name, label, output string }{{"web_search", query, searchSummary}, {"web_fetch", resultURL, pageMarkdown}} {
		input, output, err := s.ToolCallDetails(ctx, "one", chat.ID, rows[i].ID)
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
	s := testService(t)
	s.ToolChannels = toolfixture.Enable(t, s.DB, toolchannel.Channel{Kind: toolchannel.Search, Provider: "openserp", Endpoint: upstream.URL})
	chat := ordinaryTest(t, s)
	submitTest(t, s, chat.ID, "Delegate source research", "steer")
	language := &capturedPromptModel{reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return webFixtureCall("subagent_task", `{"task_name":"source_research","role":"researcher","message":"Search for evidence"}`), nil
		case 2:
			return webFixtureCall("web_search", `{"query":"evidence","count":1}`), nil
		case 3:
			return residentTextStream("Found a source"), nil
		default:
			return residentTextStream("Checked the research"), nil
		}
	}}
	s.Model = language
	if err := s.run(t.Context(), nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if searches.Load() != 1 {
		t.Fatalf("researcher search calls = %d, want 1", searches.Load())
	}
	if len(language.calls) != 4 {
		t.Fatalf("expected four model requests, got %d", len(language.calls))
	}
	child := language.calls[1]
	if !promptTool(child, "web_search") || promptTool(child, "web_fetch") {
		t.Error("researcher tool list does not match deployment configuration")
	}
	output := memoryToolResult(t, language.calls[2], "web_search")
	requirePromptText(t, output, "Search evidence", "https://example.com/source", "Evidence found by a researcher.", "bing")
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
	s := testService(t)
	s.ToolChannels = toolfixture.Enable(t, s.DB, toolchannel.Channel{Kind: toolchannel.Search, Provider: "openserp", Endpoint: upstream.URL})
	j := job{account: "one", kind: "ordinary"}
	if _, _, err := s.prepareTools(t.Context(), &j); err != nil {
		t.Fatal(err)
	}
	available := j.web
	if len(available) != 1 || available[0].Info().Name != "web_search" {
		t.Fatal("expected only web_search")
	}
	search := available[0]
	for _, test := range []struct{ name, input string }{
		{"zero count", `{"query":"fixture","count":0}`},
		{"count over maximum", `{"query":"fixture","count":51}`},
		{"query over maximum", `{"query":"` + strings.Repeat("搜", 1025) + `"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := search.Run(t.Context(), model.ToolCall{Name: "web_search", Input: test.input})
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
	s, _, _ := testAgentTickOwner(t)
	long := strings.Repeat("搜", 1025)
	if _, err := s.PutTickSubscription(ctx, "one", TickSubscription{Target: long}); err != nil {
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
	tools, _, err := s.prepareTools(ctx, &job{account: "one", kind: "ordinary"})
	if err != nil {
		t.Fatal(err)
	}
	search := knowledgeFixtureTool(t, tools, "web_search")
	requirePromptText(t, search.Info().Description, "2 characters", "2 results")
	check := func(input string, wantError bool) {
		t.Helper()
		result, err := search.Run(ctx, model.ToolCall{Name: "web_search", Input: input})
		if err != nil || result.IsError != wantError {
			t.Fatalf("search: %+v, %v", result, err)
		}
	}
	check(`{"query":"查询"}`, false)
	check(`{"query":"查询词"}`, true)
	check(`{"query":"查询","count":3}`, true)
	if _, err := s.PutTickSubscription(ctx, "one", TickSubscription{Target: "查询词"}); err != ErrInvalid {
		t.Fatalf("overlong topic: %v", err)
	}
	if _, err := s.PutTickSubscription(ctx, "one", TickSubscription{Target: "https://example.org/updates"}); err != nil {
		t.Fatalf("URL treated as search keywords: %v", err)
	}
	selectChannel(1025, 51)
	check(`{"query":"`+long+`","count":51}`, false)
	if _, err := s.PutTickSubscription(ctx, "one", TickSubscription{Target: long}); err != nil {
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
	s := testService(t)
	s.ToolChannels = toolfixture.Enable(t, s.DB, toolchannel.Channel{Kind: toolchannel.Search, Provider: "openserp", Endpoint: upstream.URL, FetchEnabled: true})
	j := job{account: "one", kind: "ordinary"}
	if _, _, err := s.prepareTools(t.Context(), &j); err != nil {
		t.Fatal(err)
	}
	for _, item := range j.web {
		if item.Info().Name != "web_fetch" {
			continue
		}
		result, err := item.Run(t.Context(), model.ToolCall{Name: "web_fetch", Input: `{"url":"https://example.com"}`})
		if err != nil || result.IsError || !utf8.ValidString(result.Content) || !strings.HasSuffix(result.Content, page) {
			t.Fatalf("unexpected truncated fetch result: bytes=%d, runes=%d, tool error=%t, err=%v", len(result.Content), strings.Count(result.Content, "界"), result.IsError, err)
		}
		return
	}
	t.Fatal("web_fetch is missing")
}

func webFixtureCall(name, input string) model.StreamResponse {
	return residentPartsStream(
		model.StreamPart{Type: model.StreamPartTypeToolCall, ID: name + "-fixture", ToolCallName: name, ToolCallInput: input},
		model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
	)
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
	s := testService(t)
	ctx := t.Context()
	enablePaidTool(t, s, toolchannel.Channel{Kind: toolchannel.Search, Provider: "openserp", Endpoint: server.URL, FetchEnabled: true, Price: "5", FetchPrice: "3"})
	j := job{account: "one", kind: "ordinary"}
	items, _, err := s.prepareTools(ctx, &j)
	if err != nil {
		t.Fatal(err)
	}
	search := knowledgeFixtureTool(t, items, "web_search")
	fetch := knowledgeFixtureTool(t, items, "web_fetch")
	fetchCall := model.ToolCall{Name: "web_fetch", Input: `{"url":"https://one.example.org"}`}
	for _, query := range []string{"empty", "match"} {
		result, err := search.Run(ctx, model.ToolCall{Name: "web_search", Input: `{"query":"` + query + `"}`})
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
