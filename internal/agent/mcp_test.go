package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	logrow "clara/ent/cloud/requestlog"
	"clara/internal/audit"
	"clara/internal/toolchannel"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func mcpFixture(t *testing.T, sse bool) (toolchannel.Channel, *atomic.Int32) {
	t.Helper()
	server := sdk.NewServer(&sdk.Implementation{Name: "maps", Version: "1"}, &sdk.ServerOptions{PageSize: 1})
	var count atomic.Int32
	cfg := toolchannel.Channel{Name: "地图", Kind: "mcp", Provider: "mcp", Enabled: true, Price: "5", Secret: `{"Authorization":"test"}`, MCPTransport: "streamable_http"}
	for _, name := range []string{"locations", "route", "weather", "broken", "empty"} {
		sdk.AddTool(server, &sdk.Tool{Name: name}, func(_ context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
			count.Add(1)
			out := &sdk.CallToolResult{IsError: name == "broken"}
			if name != "empty" {
				out.Content = []sdk.Content{&sdk.TextContent{Text: "called " + name}}
			}
			return out, nil, nil
		})
		cfg.MCPTools = append(cfg.MCPTools, toolchannel.MCPTool{Name: name, ReadOnly: name != "empty", Enabled: true, Price: map[string]string{"route": "20", "weather": "0"}[name], InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)})
	}
	get := func(*http.Request) *sdk.Server { return server }
	var handler http.Handler = sdk.NewStreamableHTTPHandler(get, nil)
	if sse {
		handler = sdk.NewSSEHandler(get, nil)
		cfg.MCPTransport = "sse"
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "test" {
			t.Error("missing stored credential")
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	cfg.Endpoint = srv.URL
	return cfg, &count
}

func TestMCPDynamicTools(t *testing.T) {
	for _, child := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "researcher"}[child], func(t *testing.T) {
			cfg, count := mcpFixture(t, child)
			s := testService(t)
			enablePaidTool(t, s, cfg)
			if child {
				cfg.Name = "Other"
				enablePaidTool(t, s, cfg)
			}
			chat := ordinaryTest(t, s)
			submitTest(t, s, chat.ID, "Plan route", "steer")
			var chosen string
			language := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				if child {
					if step == 1 {
						return webFixtureCall("clara__subagent__spawn", `{"name":"directions","role":"researcher","task":"Find a route","tools":["mcp__server"],"wait":true}`), nil
					}
					step--
				}
				var names []string
				for _, fn := range availableTools(call) {
					if strings.HasPrefix(fn.GetName(), "mcp__") {
						names = append(names, fn.GetName())
					}
				}
				switch step {
				case 1:
					want := 5
					if child {
						want = 4
					}
					chosen = "mcp__server__route"
					if len(names) != want || !slices.Contains(names, chosen) || promptTool(call, mcpSearchName) == child || count.Load() != 0 {
						t.Errorf("initial tools %v, child=%t", names, child)
					}
					for _, name := range names {
						if core.ScriptNamespace(name) != "mcp__server" || child && name == "mcp__server__empty" {
							t.Errorf("ungranted tool %q", name)
						}
					}
					return webFixtureCall(chosen, "{}"), nil
				case 2:
					if count.Load() != 1 {
						t.Errorf("tool call count %d", count.Load())
					}
				}
				return residentTextStream("Done"), nil
			}}
			s.Model = language
			if err := s.run(t.Context(), nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if chosen == "" || count.Load() != 1 {
				t.Fatalf("selected=%s, count=%d", chosen, count.Load())
			}
			row, err := s.DB.RequestLog.Query().Where(logrow.KindEQ("mcp")).Only(t.Context())
			if err != nil || row.Alias != "地图 · route" || row.Amount == nil || *row.Amount != "0.02" {
				t.Fatalf("bill %+v %v", row, err)
			}
		})
	}
}

func TestMCPBillingAndRevocation(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	cfg, count := mcpFixture(t, false)
	cfg.MCPTools[1].OutputSchema = json.RawMessage(`{"type":"object","properties":{"distance":{"type":"integer"}}}`)
	enablePaidTool(t, s, cfg)
	j := job{account: "one", kind: "ordinary"}
	tools, _, err := s.prepareTools(ctx, &j)
	if err != nil {
		t.Fatal(err)
	}
	defer j.mcp.close()
	search := knowledgeFixtureTool(t, tools, mcpSearchName)
	find := func(query string) tool.Tool {
		t.Helper()
		result, err := search.Run(ctx, model.ToolCall{Input: `{"query":"` + query + `"}`})
		if err != nil || result.IsError {
			t.Fatal(result, err)
		}
		history := []model.Message{{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ClientMetadata: result.Metadata}}}}
		found := j.mcp.loaded(tools, history, codingRole)
		if len(found) != len(tools) {
			t.Fatalf("duplicate tool after search: %q", query)
		}
		return knowledgeFixtureTool(t, found, "mcp__server__"+query)
	}
	if result, err := search.Run(ctx, model.ToolCall{Input: `{"query":"地图"}`}); err != nil || result.Metadata != "" || !strings.Contains(result.Content, "5 matches") {
		t.Fatalf("wide search %+v, %v", result, err)
	}
	for _, name := range []string{"locations", "route", "weather", "broken", "empty"} {
		fn := find(name)
		if !strings.Contains(string(fn.Info().OutputSchema), `"structuredContent"`) {
			t.Fatalf("missing MCP result schema: %s", fn.Info().OutputSchema)
		}
		res, err := fn.Run(ctx, model.ToolCall{Input: "{}"})
		raw, ok := res.ScriptValue.(json.RawMessage)
		if !ok || !strings.Contains(string(raw), `"content":[`) || strings.Contains(string(raw), `"isError":true`) != (name == "broken") {
			t.Fatalf("%s script result: %s", name, raw)
		}
		if err != nil || res.IsError != (name == "broken") {
			t.Fatalf("%s: %v %v", name, res, err)
		}
	}
	old := find("route")
	if !strings.Contains(string(old.Info().OutputSchema), `"distance"`) {
		t.Fatalf("lost output schema: %s", old.Info().OutputSchema)
	}
	current, _, err := s.ToolChannels.ResolveMCP(ctx, "one", j.mcp.items[j.mcp.names[0]].id, "route")
	if err != nil {
		t.Fatal(err)
	}
	current.MCPTools[1].Price = ""
	current, err = s.ToolChannels.Put(ctx, audit.Actor{}, current, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := old.Run(ctx, model.ToolCall{Input: "{}"}); err != nil || res.IsError {
		t.Fatal(res, err)
	}
	current.Enabled = false
	if _, err := s.ToolChannels.Put(ctx, audit.Actor{}, current, nil); err != nil {
		t.Fatal(err)
	}
	if res, err := old.Run(ctx, model.ToolCall{Input: "{}"}); err != nil || !res.IsError {
		t.Fatal("stale tool ran", res, err)
	}
	logs, err := s.DB.RequestLog.Query().Where(logrow.KindEQ("mcp")).Order(logrow.ByID()).All(ctx)
	if err != nil || len(logs) != 6 || count.Load() != 6 {
		t.Fatalf("%d calls %d logs %v", count.Load(), len(logs), err)
	}
	for i, want := range []string{"0.005", "0.02", "0", "", "0.005", "0.005"} {
		row := logs[i]
		if want == "" {
			if row.State != "failed" || row.Amount != nil {
				t.Fatal(row)
			}
		} else if row.Amount == nil || *row.Amount != want {
			t.Fatalf("log %d: %+v", i, row)
		}
	}
}

func TestMCPModelProtocols(t *testing.T) {
	for _, protocol := range []string{"responses", "completions"} {
		t.Run(protocol, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			cfg, calls := mcpFixture(t, protocol == "responses")
			enablePaidTool(t, s, cfg)
			var steps atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Tools []struct {
						Name     string
						Function struct{ Name string }
					}
					Messages, Input json.RawMessage
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				var script bool
				for _, item := range request.Tools {
					name := item.Name
					if name == "" {
						name = item.Function.Name
					}
					if name == "codemode" {
						script = true
					}
					if name == mcpSearchName || strings.HasPrefix(name, "mcp__") {
						t.Errorf("MCP tool %q was exposed as a direct call", name)
					}
				}
				if !script {
					t.Error("missing Code Mode")
				}
				step := steps.Add(1)
				var name, args string
				switch step {
				case 1:
					name, args = "codemode", `{"code":"return await api('mcp__server')"}`
				case 2:
					if !strings.Contains(string(request.Input)+string(request.Messages), "route") || calls.Load() != 0 {
						t.Errorf("MCP namespace not discovered, calls=%d", calls.Load())
					}
					name, args = "codemode", `{"code":"return await tools.mcp.server.route({})"}`
				case 3:
					if !strings.Contains(string(request.Input)+string(request.Messages), "called route") {
						t.Error("missing MCP result")
					}
				default:
					t.Errorf("unexpected model request %d", step)
				}
				if name != "" {
					part := fixtureToolCall("", name, args)
					name, args = part.ToolCallName, part.ToolCallInput
				}
				writeToolStep(w, protocol, step, name, args)
			}))
			defer server.Close()
			useTestModelRelay(t, s, server.URL, protocol)
			chat := ordinaryTest(t, s)
			submitTest(t, s, chat.ID, "Plan a route", "steer")
			if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if steps.Load() != 3 || calls.Load() != 1 {
				t.Fatalf("requests=%d executions=%d", steps.Load(), calls.Load())
			}
		})
	}
}

func writeToolStep(w http.ResponseWriter, protocol string, step int32, name, args string) {
	w.Header().Set("Content-Type", "text/event-stream")
	id := fmt.Sprintf("call_%d", step)
	if protocol == "completions" {
		finish, delta := "stop", `{"content":"Done."}`
		if name != "" {
			finish = "tool_calls"
			delta = fmt.Sprintf(`{"tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":%q,"arguments":%q}}]}`, id, name, args)
		}
		fmt.Fprintf(w, "data: "+`{"id":"chatcmpl_mcp","model":"fixture","choices":[{"index":0,"delta":%s,"finish_reason":%q}]}`+"\n\ndata: [DONE]\n\n", delta, finish)
		return
	}
	item := `{"id":"msg_mcp","type":"message","role":"assistant","content":[{"type":"output_text","text":"Done."}]}`
	if name != "" {
		item = fmt.Sprintf(`{"id":"fc_%s","call_id":%q,"type":"function_call","name":%q,"arguments":%q}`, id, id, name, args)
		for _, event := range []string{"added", "done"} {
			fmt.Fprintf(w, "data: "+`{"type":"response.output_item.%s","output_index":0,"item":%s}`+"\n\n", event, item)
		}
	} else {
		fmt.Fprint(w, "data: "+`{"type":"response.output_text.delta","item_id":"msg_mcp","delta":"Done."}`+"\n\n")
	}
	fmt.Fprintf(w, "data: "+`{"type":"response.completed","response":{"id":"resp_mcp","object":"response","model":"fixture","status":"completed","output":[%s]}}`+"\n\n", item)
}

func TestMCPSearchPagingAndRestoredSelection(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	cfg, count := mcpFixture(t, false)
	enablePaidTool(t, s, cfg)
	cfg.Name = "第二地图"
	enablePaidTool(t, s, cfg)
	_, catalog, err := s.ToolChannels.AvailableForRun(ctx, "one")
	if err != nil || len(catalog) != 2 {
		t.Fatal(err, len(catalog))
	}
	r := newMCPRun(s.ToolChannels, "one", catalog)
	defer r.close()
	if len(r.allowed(pdfRole)) != 0 || len(r.allowed(researcherRole)) != 8 {
		t.Fatal("unexpected child tools")
	}
	search := r.appendSearch(nil, codingRole)[0]
	outputs := conversationOutputs{s.DB, chat.ID}
	paged := core.WithToolLimits(ctx, core.ToolLimits{OutputBytes: 32, Store: outputs})
	wide, err := search.Run(paged, model.ToolCall{Input: `{"query":"route"}`})
	if err != nil || wide.IsError || wide.Metadata != "" || !strings.Contains(wide.Content, "read_output") {
		t.Fatal(wide, err)
	}
	row, err := s.DB.ToolOutput.Query().Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	one, two := mcpName(catalog[0].ID, catalog[0].MCPTools[1]), mcpName(catalog[1].ID, catalog[1].MCPTools[1])
	first, second := r.items[one].alias, r.items[two].alias
	if first == second || core.ScriptNamespace(first) == core.ScriptNamespace(second) || !strings.Contains(string(row.Content), first) || !strings.Contains(string(row.Content), second) {
		t.Fatalf("missing matches: %s", row.Content)
	}
	read, err := search.Run(tool.WithPlanMode(ctx, true), model.ToolCall{Input: `{"query":"empty"}`})
	if err != nil || read.Metadata != "" || !strings.Contains(read.Content, "No matching") {
		t.Fatal(read, err)
	}
	args := fmt.Sprintf(`{"query":%q}`, two)
	selected, err := search.Run(tool.WithPlanMode(ctx, true), model.ToolCall{Input: args})
	if err != nil || selected.IsError || selected.Metadata == "" {
		t.Fatal(selected, err)
	}
	if !strings.Contains(selected.Content, second) {
		t.Fatalf("legacy lookup: %s", selected.Content)
	}
	// Simulate a selection made by a Cloud build that only knew opaque IDs.
	selected = model.WithResponseMetadata(selected, mcpSelection{Name: two})
	history := []model.Message{
		model.NewUserMessage(strings.Repeat("old", 3000)),
		model.NewUserMessage("Plan a route"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "search", ToolName: mcpSearchName, Input: args}}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: "search", Output: model.ToolResultOutputContentText{Text: selected.Content}, ClientMetadata: selected.Metadata}}},
	}
	p := requestPrompt{tools: r.loaded([]tool.Tool{search}, history, codingRole)}
	compacted, err := p.prepare(ctx, &promptBudgetModel{window: 128000}, history, prompt.Window{}, true)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(compacted.History)
	if err != nil {
		t.Fatal(err)
	}
	var restored []model.Message
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	window, err := prompt.LoadWindow(compacted.ContextState)
	if err != nil || !window.Matches(restored) {
		t.Fatalf("MCP handoff invalidated the automatic checkpoint: %v", err)
	}
	s.Model = &promptBudgetModel{window: 128000}
	manual, next, err := s.compactWindow(ctx, chat, "test", restored, window)
	if err != nil || !next.Matches(manual) || !slices.Equal(mcpSelections(manual), []string{two}) {
		t.Fatalf("manual compaction lost the MCP selection or checkpoint: %v", err)
	}
	restarted := newMCPRun(s.ToolChannels, "one", catalog)
	defer restarted.close()
	loaded := restarted.loaded(nil, restored, residentRole)
	if len(loaded) != 1 || loaded[0].Info().Name != two || loaded[0].Info().Effect != tool.EffectRead {
		t.Fatal("selection lost after compaction and restore")
	}
	if more := restarted.loaded(nil, append(restored, model.NewUserMessage("New task")), codingRole); len(more) != 0 {
		t.Fatal("selection leaked to new turn")
	}
	if result, err := loaded[0].Run(ctx, model.ToolCall{Input: `{"bad":1}`}); err != nil || !result.IsError {
		t.Fatal("invalid arguments accepted", result, err)
	}
	catalog[1].MCPTools[1].ReadOnly = false
	if _, err := s.ToolChannels.Put(ctx, audit.Actor{}, catalog[1], nil); err != nil {
		t.Fatal(err)
	}
	if result, err := loaded[0].Run(ctx, model.ToolCall{Input: "{}"}); err != nil || !result.IsError {
		t.Fatal("changed signature accepted", result, err)
	}
	settings, err := s.ToolChannels.Wallet.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.Tiers[0].Rights.MCPChannelIDs = nil
	if _, err := s.ToolChannels.Wallet.SaveCatalog(ctx, audit.Actor{}, settings.Revision, settings); err != nil {
		t.Fatal(err)
	}
	if result, err := r.invoke(ctx, one, r.items[one], []byte("{}")); err != nil || !result.IsError {
		t.Fatal("revoked tool ran", result, err)
	}
	if n, err := s.DB.RequestLog.Query().Where(logrow.KindEQ("mcp")).Count(ctx); err != nil || n != 0 || count.Load() != 0 {
		t.Fatalf("calls=%d logs=%d error=%v", count.Load(), n, err)
	}
}

func TestMCPPriceSnapshotAndOfflineService(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	cfg, count := mcpFixture(t, false)
	enablePaidTool(t, s, cfg)
	offline := httptest.NewServer(http.NotFoundHandler())
	offline.Close()
	cfg.Endpoint, cfg.Name = offline.URL, "Offline"
	enablePaidTool(t, s, cfg)
	_, catalog, err := s.ToolChannels.AvailableForRun(ctx, "one")
	if err != nil || len(catalog) != 2 {
		t.Fatal(err, len(catalog))
	}
	r := newMCPRun(s.ToolChannels, "one", catalog)
	defer r.close()
	invoke := func(c toolchannel.Channel, failed bool) {
		t.Helper()
		name := mcpName(c.ID, c.MCPTools[0])
		res, err := r.invoke(ctx, name, r.items[name], []byte("{}"))
		if err != nil || res.IsError != failed {
			t.Fatal(res, err)
		}
	}
	invoke(catalog[1], true)
	c := catalog[0]
	started, err := s.ToolChannels.StartMCP(ctx, "one", c, c.MCPTools[0])
	if err != nil {
		t.Fatal(err)
	}
	c.Price = "8"
	if _, err := s.ToolChannels.Put(ctx, audit.Actor{}, c, nil); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := started.Finish(ctx, 1, nil); err != nil {
			t.Fatal(err)
		}
	}
	invoke(c, false)
	logs, err := s.DB.RequestLog.Query().Where(logrow.KindEQ("mcp")).Order(logrow.ByID()).All(ctx)
	if err != nil || len(logs) != 3 || logs[0].State != "failed" || logs[0].Amount != nil || logs[1].Amount == nil || *logs[1].Amount != "0.005" || logs[2].Amount == nil || *logs[2].Amount != "0.008" {
		t.Fatalf("price snapshot changed: %v, %v", logs, err)
	}
	overview, err := s.ToolChannels.Wallet.Overview(ctx, "one")
	if err != nil || overview.Balance != "0.987" || count.Load() != 1 {
		t.Fatalf("balance %s calls %d error %v", overview.Balance, count.Load(), err)
	}
}

func TestMCPResumeKeepsServiceIdentity(t *testing.T) {
	channel := func(id string) toolchannel.Channel {
		return toolchannel.Channel{ID: id, Name: "maps", MCPTools: []toolchannel.MCPTool{
			{Name: "route", ReadOnly: true, Enabled: true, InputSchema: json.RawMessage(`{"type":"object"}`)},
			{Name: "post", Enabled: true, InputSchema: json.RawMessage(`{"type":"object"}`)},
		}}
	}
	a, b, c := channel("first"), channel("second"), channel("new")
	original := newMCPRun(nil, "one", []toolchannel.Channel{a, b})
	state := &checkpoint{}
	original.pin(state)
	original.plan = true
	if got := original.appendSearch(nil, codingRole); len(got) != 3 {
		t.Fatalf("plan must expose search and two read-only tools, got %d", len(got))
	}
	id := mcpName(a.ID, a.MCPTools[0])
	alias := original.items[id].alias
	if alias == "mcp__maps__route" {
		t.Fatal("ambiguous service names")
	}
	a.MCPTools[1].ReadOnly = true
	restored := newMCPRun(nil, "one", []toolchannel.Channel{c, a})
	restored.pin(state)
	if len(restored.names) != 1 || restored.names[0] != id || restored.items[id].alias != alias {
		t.Fatalf("rebound tool or changed signature: %+v", restored.items)
	}
	items := restored.appendSearch(nil, codingRole)
	legacy := []model.Message{{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ClientMetadata: fmt.Sprintf(`{"mcp_tool":%q}`, id)}}}}
	loaded := restored.loaded(items, legacy, codingRole)
	if len(loaded) != 2 || loaded[1].Info().Name != id || items[1].Info().Name != alias {
		t.Fatalf("legacy binding duplicated or mutated the service catalog")
	}
}
