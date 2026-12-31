package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	logrow "clara/ent/cloud/requestlog"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/channels/cloud/tools"
	mcptools "clara/internal/selected/chat/agent/mcp"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/roles"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestMCPDynamicTools(t *testing.T) {
	for _, child := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "researcher"}[child], func(t *testing.T) {
			cfg, count := agenttest.McpFixture(t, child)
			s := agenttest.New(t)
			agenttest.EnablePaidTool(t, s, cfg)
			if child {
				cfg.Name = "Other"
				agenttest.EnablePaidTool(t, s, cfg)
			}
			chat := agenttest.OrdinaryTest(t, s)
			agenttest.SubmitTest(t, s, chat.ID, "Plan route", "steer")
			var chosen string
			language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				if child {
					if step == 1 {
						return agenttest.WebFixtureCall("clara__subagent__spawn", `{"name":"directions","role":"researcher","task":"Find a route","tools":["mcp__server"],"wait":true}`), nil
					}
					step--
				}
				var names []string
				for _, fn := range agenttest.AvailableTools(call) {
					if strings.HasPrefix(fn.GetName(), "mcp__") {
						names = append(names, fn.GetName())
					}
				}
				switch step {
				case 1:
					want := 9
					if child {
						want = 8
					}
					chosen = "mcp__server__route"
					if len(names) != want || !slices.Contains(names, chosen) || agenttest.PromptTool(call, "mcp_search") || count.Load() != 0 {
						t.Errorf("initial tools %v, child=%t", names, child)
					}
					for _, name := range names {
						if core.ScriptNamespace(name) != "mcp__server" || child && name == "mcp__server__empty" {
							t.Errorf("ungranted tool %q", name)
						}
					}
					return agenttest.WebFixtureCall(chosen, "{}"), nil
				case 2:
					if count.Load() != 1 {
						t.Errorf("tool call count %d", count.Load())
					}
				}
				return agenttest.ResidentTextStream("Done"), nil
			}}
			s.Model = language
			if err := s.Execution.Run(t.Context(), agenttest.NextJob(t, s, chat.ID)); err != nil {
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
	s := agenttest.New(t)
	cfg, count := agenttest.McpFixture(t, false)
	cfg.MCPTools[1].OutputSchema = json.RawMessage(`{"type":"object","properties":{"distance":{"type":"integer"}}}`)
	agenttest.EnablePaidTool(t, s, cfg)
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "ordinary"}}
	tools, _, err := s.Tools.PrepareTools(ctx, &j)
	if err != nil {
		t.Fatal(err)
	}
	defer j.MCP.Close()
	find := func(query string) tool.Tool {
		t.Helper()
		return agenttest.KnowledgeFixtureTool(t, tools, "mcp__server__"+query)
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
	current, _, err := s.ToolChannels.ResolveMCP(ctx, "one", j.MCP.Items[j.MCP.Names[0]].ID, "route")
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
			s := agenttest.New(t)
			cfg, calls := agenttest.McpFixture(t, protocol == "responses")
			agenttest.EnablePaidTool(t, s, cfg)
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
					if name == "mcp_search" || strings.HasPrefix(name, "mcp__") {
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
					part := agenttest.FixtureToolCall("", name, args)
					name, args = part.ToolCallName, part.ToolCallInput
				}
				agenttest.WriteToolStep(w, protocol, step, name, args)
			}))
			defer server.Close()
			agenttest.UseTestModelRelay(t, s, server.URL, protocol)
			chat := agenttest.OrdinaryTest(t, s)
			agenttest.SubmitTest(t, s, chat.ID, "Plan a route", "steer")
			if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if steps.Load() != 3 || calls.Load() != 1 {
				t.Fatalf("requests=%d executions=%d", steps.Load(), calls.Load())
			}
		})
	}
}

func TestMCPNamesAndRevocation(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	cfg, count := agenttest.McpFixture(t, false)
	agenttest.EnablePaidTool(t, s, cfg)
	cfg.Name = "第二地图"
	agenttest.EnablePaidTool(t, s, cfg)
	_, catalog, err := s.ToolChannels.AvailableForRun(ctx, "one")
	if err != nil || len(catalog) != 2 {
		t.Fatal(err, len(catalog))
	}
	r := mcptools.New(s.ToolChannels, "one", catalog)
	defer r.Close()
	if len(r.Allowed(roles.ResearcherRole)) != 16 {
		t.Fatal("unexpected child tools")
	}
	one, two := mcptools.McpName(catalog[0].ID, catalog[0].MCPTools[1]), mcptools.McpName(catalog[1].ID, catalog[1].MCPTools[1])
	first, second := r.Items[one].Alias, r.Items[two].Alias
	if first == second || core.ScriptNamespace(first) == core.ScriptNamespace(second) {
		t.Fatal(first, second)
	}
	loaded := agenttest.KnowledgeFixtureTool(t, r.AppendTools(nil, roles.CodingRole), second)
	if result, err := loaded.Run(ctx, model.ToolCall{Input: `{"bad":1}`}); err != nil || !result.IsError {
		t.Fatal("invalid arguments accepted", result, err)
	}
	catalog[1].MCPTools[1].ReadOnly = false
	if _, err := s.ToolChannels.Put(ctx, audit.Actor{}, catalog[1], nil); err != nil {
		t.Fatal(err)
	}
	if result, err := loaded.Run(ctx, model.ToolCall{Input: "{}"}); err != nil || !result.IsError {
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
	if result, err := r.Invoke(ctx, one, r.Items[one], []byte("{}")); err != nil || !result.IsError {
		t.Fatal("revoked tool ran", result, err)
	}
	if n, err := s.DB.RequestLog.Query().Where(logrow.KindEQ("mcp")).Count(ctx); err != nil || n != 0 || count.Load() != 0 {
		t.Fatalf("calls=%d logs=%d error=%v", count.Load(), n, err)
	}
}

func TestMCPPriceSnapshotAndOfflineService(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	cfg, count := agenttest.McpFixture(t, false)
	agenttest.EnablePaidTool(t, s, cfg)
	offline := httptest.NewServer(http.NotFoundHandler())
	offline.Close()
	cfg.Endpoint, cfg.Name = offline.URL, "Offline"
	agenttest.EnablePaidTool(t, s, cfg)
	_, catalog, err := s.ToolChannels.AvailableForRun(ctx, "one")
	if err != nil || len(catalog) != 2 {
		t.Fatal(err, len(catalog))
	}
	r := mcptools.New(s.ToolChannels, "one", catalog)
	defer r.Close()
	invoke := func(c toolchannel.Channel, failed bool) {
		t.Helper()
		name := mcptools.McpName(c.ID, c.MCPTools[0])
		res, err := r.Invoke(ctx, name, r.Items[name], []byte("{}"))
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
	original := mcptools.New(nil, "one", []toolchannel.Channel{a, b})
	state := &checkpoint.State{}
	original.Pin(&state.MCPBindings)
	original.Plan = true
	if got := original.AppendTools(nil, roles.CodingRole); len(got) != 2 {
		t.Fatalf("plan must expose only two read-only tools, got %d", len(got))
	}
	id := mcptools.McpName(a.ID, a.MCPTools[0])
	alias := original.Items[id].Alias
	if alias == "mcp__maps__route" {
		t.Fatal("ambiguous service names")
	}
	a.MCPTools[1].ReadOnly = true
	restored := mcptools.New(nil, "one", []toolchannel.Channel{c, a})
	restored.Pin(&state.MCPBindings)
	if len(restored.Names) != 1 || restored.Names[0] != id || restored.Items[id].Alias != alias {
		t.Fatalf("rebound tool or changed signature: %+v", restored.Items)
	}
	items := restored.AppendTools(nil, roles.CodingRole)
	if len(items) != 1 || items[0].Info().Name != alias {
		t.Fatal("resumed tool lost its original alias")
	}
}

func TestMCPResourcesAndPrompts(t *testing.T) {
	s := agenttest.New(t)
	cfg, _ := agenttest.McpFixture(t, false)
	for _, name := range []string{"list_resources", "list-prompts", "clara-list-prompts"} {
		cfg.MCPTools = append(cfg.MCPTools, toolchannel.MCPTool{Name: name, Enabled: true, InputSchema: json.RawMessage(`{"type":"object"}`)})
	}
	agenttest.EnablePaidTool(t, s, cfg)
	j := turnstate.Job{Identity: turnstate.Identity{Account: "one", Kind: "ordinary"}}
	tools, _, err := s.Tools.PrepareTools(t.Context(), &j)
	if err != nil {
		t.Fatal(err)
	}
	defer j.MCP.Close()
	for _, name := range []string{"list_resources", "list_prompts", "clara_list_prompts"} {
		agenttest.KnowledgeFixtureTool(t, tools, "mcp__server__"+name)
	}
	for _, tc := range []struct{ method, input, want string }{
		{"clara_list_resources", "{}", "maps://beta"},
		{"read_resource", `{"uri":"maps://beta"}`, "data beta\nresource maps://beta contains 3 bytes of application/octet-stream"},
		{"clara_clara_list_prompts", "{}", "beta"},
		{"get_prompt", `{"name":"alpha"}`, "prompt alpha"},
	} {
		item := agenttest.KnowledgeFixtureTool(t, tools, "mcp__server__"+tc.method)
		res, err := item.Run(t.Context(), model.ToolCall{Input: tc.input})
		if err != nil || res.IsError || !strings.Contains(res.Content, tc.want) {
			t.Fatalf("%s: %v %+v", tc.method, err, res)
		}
	}
}
