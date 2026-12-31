package agenttest

import (
	"strings"
	"testing"

	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/pkg/model"
)

func WriteTestMemory(t *testing.T, service *agent.Service, value string) {
	t.Helper()
	if err := service.Blobs.Scope(blob.Memory).Write(t.Context(), "one", blob.MemoryPath, []byte(value), 0600, false, true); err != nil {
		t.Fatal(err)
	}
}

func RequireMemoryImmediatelyBefore(t *testing.T, call model.Call, memory, input string) {
	t.Helper()
	for i, message := range call.Prompt {
		if !strings.Contains(PromptLayerText(model.Call{Prompt: []model.Message{message}}, model.MessageRoleUser), input) {
			continue
		}
		if i == 0 || strings.Contains(PromptLayerText(model.Call{Prompt: []model.Message{message}}, model.MessageRoleUser), memory) {
			t.Fatalf("memory was merged into input %q", input)
		}
		for _, part := range call.Prompt[i-1].Content {
			text, ok := model.AsMessagePart[model.TextPart](part)
			if ok && strings.Contains(text.Text, "# MEMORY.md") && strings.Contains(text.Text, memory) {
				return
			}
		}
		t.Fatalf("memory %q was not immediately before input %q", memory, input)
	}
	t.Fatalf("model did not receive %q", input)
}

func MemoryToolResult(t *testing.T, call model.Call, name string) string {
	t.Helper()
	for _, message := range call.Prompt {
		for _, part := range message.Content {
			result, ok := model.AsMessagePart[model.ToolResultPart](part)
			if !ok || result.ToolCallID != name+"-fixture" {
				continue
			}
			if text, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Output); ok {
				return text.Text
			}
			t.Fatalf("unexpected %s result: %+v", name, result.Output)
		}
	}
	t.Fatalf("missing %s result", name)
	return ""
}
