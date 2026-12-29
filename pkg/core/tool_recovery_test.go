package core

import (
	"testing"

	"clara/pkg/model"
)

func TestRetiredTool(t *testing.T) {
	staged := []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolName: "provider_search", ProviderExecuted: true},
		model.ToolCallPart{ToolName: "mcp__example__action"},
		model.ToolCallPart{ToolName: "codemode"},
	}}}
	current := []byte(`{"journal":{"tools":[{"name":"grep"}],"calls":[{"name":"clara__session__send"}]}}`)
	if name := RetiredTool(staged, current); name != "" {
		t.Fatalf("valid tool rejected: %s", name)
	}
	if name := RetiredTool(staged, []byte(`{"journal":{"calls":[{"name":"glob","status":"queued"}]}}`)); name != "glob" {
		t.Fatal(name)
	}
	staged[0].Content = append(staged[0].Content, model.ToolCallPart{ToolName: "grep"})
	if name := RetiredTool(staged, nil); name != "grep" {
		t.Fatal(name)
	}
}
