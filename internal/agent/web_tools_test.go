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

	"clara-cloud/ent/event"
	"clara-cloud/internal/websearch"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
)

func TestWebToolsByAgentRole(t *testing.T) {
	s := testService(t)
	for _, configuration := range []struct {
		name         string
		config       websearch.Config
		fetchEnabled bool
		wantSearch   bool
		wantFetch    bool
	}{
		{name: "unconfigured", fetchEnabled: true},
		{name: "search only", config: websearch.Config{Provider: websearch.ProviderOpenSERP, OpenSERPBaseURL: "https://example.com"}, wantSearch: true},
		{name: "search and fetch", config: websearch.Config{Provider: websearch.ProviderDeepSeek, DeepSeekAPIKey: "test"},
			fetchEnabled: true, wantSearch: true, wantFetch: true},
	} {
		t.Run(configuration.name, func(t *testing.T) {
			client, err := websearch.New(configuration.config)
			if err != nil {
				t.Fatal(err)
			}
			s.WebSearch, s.WebFetchEnabled = client, configuration.fetchEnabled
			for _, mode := range []struct {
				name string
				job  job
			}{
				{"ordinary", job{kind: "ordinary"}},
				{"clara", job{kind: "clara"}},
				{"plan", job{kind: "ordinary", plan: true}},
			} {
				t.Run(mode.name, func(t *testing.T) {
					tools, _ := s.assembleTools(mode.job)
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
	client, err := websearch.New(websearch.Config{Provider: websearch.ProviderDeepSeek, DeepSeekBaseURL: upstream.URL, DeepSeekAPIKey: "web-tool-test"})
	if err != nil {
		t.Fatal(err)
	}
	s.WebSearch, s.WebFetchEnabled = client, true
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
	client, err := websearch.New(websearch.Config{Provider: websearch.ProviderOpenSERP, OpenSERPBaseURL: upstream.URL})
	if err != nil {
		t.Fatal(err)
	}
	s.WebSearch = client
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
	client, err := websearch.New(websearch.Config{Provider: websearch.ProviderOpenSERP, OpenSERPBaseURL: upstream.URL})
	if err != nil {
		t.Fatal(err)
	}
	s := Service{WebSearch: client}
	available := s.webTools()
	if len(available) != 1 || available[0].Info().Name != "web_search" {
		t.Fatal("expected only web_search")
	}
	search := available[0]
	for _, test := range []struct{ name, input string }{
		{"zero count", `{"query":"fixture","count":0}`},
		{"count over maximum", `{"query":"fixture","count":51}`},
		{"query over maximum", `{"query":"` + strings.Repeat("搜", 129) + `"}`},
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

func TestWebFetchTruncatesMarkdownOnRuneBoundary(t *testing.T) {
	const contentLimit = 128 << 10
	page := strings.Repeat("界", contentLimit/3+1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"title": "Long page", "markdown": page})
	}))
	t.Cleanup(upstream.Close)
	client, err := websearch.New(websearch.Config{Provider: websearch.ProviderOpenSERP, OpenSERPBaseURL: upstream.URL})
	if err != nil {
		t.Fatal(err)
	}
	s := Service{WebSearch: client, WebFetchEnabled: true}
	for _, item := range s.webTools() {
		if item.Info().Name != "web_fetch" {
			continue
		}
		result, err := item.Run(t.Context(), model.ToolCall{Name: "web_fetch", Input: `{"url":"https://example.com"}`})
		if err != nil || result.IsError || !utf8.ValidString(result.Content) || strings.Count(result.Content, "界") != contentLimit/3 || !strings.Contains(strings.ToLower(result.Content), "truncated") {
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
