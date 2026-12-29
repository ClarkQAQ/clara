package subagent

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/mcp"
	"clara/pkg/tool/plan"
)

type mcpNameFixture struct {
	mcp.Caller
	tools []mcp.Tool
}

func (f mcpNameFixture) CanonicalTools() []mcp.Tool { return f.tools }
func (f mcpNameFixture) CallTool(_ context.Context, server, name string, _ json.RawMessage) (tool.Result, error) {
	return tool.TextResult(server + "/" + name), nil
}

func TestMCPCatalogNamesBeforeFiltering(t *testing.T) {
	fixture := mcpNameFixture{tools: []mcp.Tool{
		{Server: "a-b", Name: "get__item", ReadOnly: true},
		{Server: "a-b", Name: "list-resources"},
		{Server: "a_b", Name: "get__item", ReadOnly: true},
	}}
	catalog := mcp.Tools{Caller: fixture, Servers: []string{"a_b", "a-b", "prompts"}}
	tools := catalog.Tools()
	if len(tools) != 15 {
		t.Fatalf("tools: %v", toolNames(tools))
	}
	names := map[string]tool.Tool{}
	for _, item := range tools {
		name := item.Info().Name
		if names[name] != nil {
			t.Fatal("duplicate name", name)
		}
		names[name] = item
	}
	const ns = "mcp__a_b_d44362"
	if names[ns+"__clara_list_resources"] == nil || names["mcp__prompts__get_prompt"] == nil {
		t.Fatal("missing resource helpers", toolNames(tools))
	}
	catalog.Server = "a-b"
	single := catalog.Tools()
	if len(single) != 6 {
		t.Fatalf("selected server: %v", toolNames(single))
	}
	for _, item := range single {
		if name := item.Info().Name; names[name] == nil || core.ScriptNamespace(name) != ns {
			t.Fatalf("different namespace for %s", name)
		}
	}
	for name, want := range map[string]string{ns + "__get__item": "a-b/get__item", ns + "__list_resources": "a-b/list-resources", "mcp__a_b__get__item": "a_b/get__item"} {
		if names[name] == nil {
			t.Fatal("missing tool", name)
		}
		got, err := names[name].Run(t.Context(), model.ToolCall{Input: "{}"})
		if err != nil || got.Content != want {
			t.Fatalf("%s = %q, %v", name, got.Content, err)
		}
	}
	scope := Scope{options: ScopeOptions{MCPTools: func(model.LanguageModel) []tool.Tool { return tools }}}
	granted := scope.subagentMCP("general", &subagentSpec{tools: []string{ns}}, nil)
	if !slices.Equal(toolNames(granted), toolNames(single)) {
		t.Fatalf("grants: %v", toolNames(granted))
	}
}
func TestPlanExplorationAuthorizesOnlyReadOnlyMCP(t *testing.T) {
	server := mcp.Tools{Server: "fixture", Caller: mcpNameFixture{tools: []mcp.Tool{
		{Server: "fixture", Name: "inspect", ReadOnly: true},
		{Server: "fixture", Name: "change"},
	}}}
	items := server.Tools()
	for _, item := range items {
		info := item.Info()
		err := plan.Exploration(t.Context(), info, model.ToolCall{})
		if (err != nil) != (info.Name == "mcp__fixture__change") {
			t.Errorf("unexpected authorization for %s: %v", info.Name, err)
		}
	}
}
