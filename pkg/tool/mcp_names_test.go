package tool

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"clara/pkg/core"
	"clara/pkg/model"
)

func TestMCPNames(t *testing.T) {
	entries := []MCPName{
		{"first", "--shared toolbox!!", "ping"},
		{"second", "shared___toolbox", "ping"},
		{"third", "shared_toolbox_a7937b", "run"},
		{"first", "--shared toolbox!!", "fetch.map"},
		{"", "svc", "a-b"},
		{"", "svc", "a_b"},
		{"", "Test", strings.Repeat("x", 63)},
		{"", "文档", "run📁"},
		{"", strings.Repeat("z", 29) + " --first", "ping"},
	}
	want := []string{
		"mcp__shared_toolbox_a7937b64__ping",
		"mcp__shared_toolbox__ping",
		"mcp__shared_toolbox_a7937b__run",
		"mcp__shared_toolbox_a7937b64__fetch_map",
		"mcp__svc__a_b_0e5c3ecc",
		"mcp__svc__a_b_7544fe5c",
		"mcp__Test__" + strings.Repeat("x", 44) + "_91d731f5",
		"mcp__server__run__",
		"mcp__" + strings.Repeat("z", 29) + "__ping",
	}
	if got := MCPNames(entries); !slices.Equal(got, want) {
		t.Fatalf("names: %q, want %q", got, want)
	}
	entries[4], entries[5] = entries[5], entries[4]
	got := MCPNames(entries)
	if got[4] != want[5] || got[5] != want[4] {
		t.Fatal("relisting changed tool names", got)
	}
}

type mcpNameFixture struct {
	MCPCaller
	tools []MCPTool
}

func (f mcpNameFixture) CanonicalTools() []MCPTool { return f.tools }
func (f mcpNameFixture) CallTool(_ context.Context, server, name string, _ json.RawMessage) (Result, error) {
	return TextResult(server + "/" + name), nil
}

func TestMCPCatalogNamesBeforeFiltering(t *testing.T) {
	fixture := mcpNameFixture{tools: []MCPTool{
		{Server: "a-b", Name: "get__item", ReadOnly: true},
		{Server: "a-b", Name: "list-resources"},
		{Server: "a_b", Name: "get__item", ReadOnly: true},
	}}
	catalog := MCPTools{Caller: fixture, Servers: []string{"a_b", "a-b", "prompts"}}
	tools := catalog.Tools()
	if len(tools) != 15 {
		t.Fatalf("tools: %v", toolNames(tools))
	}
	names := map[string]Tool{}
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
	scope := TaskScope{options: ScopeOptions{MCPTools: func(model.LanguageModel) []Tool { return tools }}}
	granted := scope.subagentMCP("general", &subagentSpec{tools: []string{ns}}, nil)
	if !slices.Equal(toolNames(granted), toolNames(single)) {
		t.Fatalf("grants: %v", toolNames(granted))
	}
}
