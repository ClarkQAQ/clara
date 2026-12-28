package prompt_test

import (
	"encoding/json"
	"strings"
	"testing"

	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestMeasureExcludesLocalRecoveryData(t *testing.T) {
	result := model.ToolResultPart{ToolCallID: "a", Output: model.ToolResultOutputContentText{Text: "回复!"}}
	history := []model.Message{model.NewUserMessage("<\n>\""), {Role: model.MessageRoleTool, Content: []model.MessagePart{result}}}
	raw, err := json.Marshal([]any{"system", history, []model.ToolInfo(nil)})
	if err != nil {
		t.Fatal(err)
	}
	history[0].Metadata = &model.MessageMetadata{Kind: "user", Subagents: map[string][]byte{"worker": []byte("private")}, ScriptState: []byte("state")}
	result.ClientMetadata = strings.Repeat("private", 1000)
	history[1].Content[0] = result
	got, err := prompt.Measure("system", history, nil)
	if history[0].Metadata == nil || history[1].Content[0].(model.ToolResultPart).ClientMetadata == "" {
		t.Fatal("measurement removed persisted recovery data")
	}
	if err != nil || got.Tokens != 5 || got.Bytes != len(raw) {
		t.Fatalf("estimate = %+v, want 5 tokens and %d bytes: %v", got, len(raw), err)
	}
}

func TestMeasureImagesAndToolDefinitions(t *testing.T) {
	file := &model.FilePart{MediaType: "image/png", Data: []byte("encoded separately")}
	result := model.ToolResultPart{Output: &model.ToolResultOutputContentMedia{
		MediaType: "image/webp", Data: strings.Repeat("A", 64<<10),
		AdditionalImages: []model.ToolImage{{MediaType: "image/png", Data: strings.Repeat("B", 64<<10)}},
	}}
	history := []model.Message{{Role: model.MessageRoleUser, Content: []model.MessagePart{file}}, {Role: model.MessageRoleTool, Content: []model.MessagePart{&result}}}
	got, err := prompt.Measure("", history, nil)
	if err != nil || got.Tokens != 3*1844 || got.Bytes > 4096 {
		t.Fatalf("image estimate = %+v: %v", got, err)
	}
	schema := map[string]any{"type": "object"}
	def := model.ToolInfo{Name: "read", Description: "file", InputSchema: schema, Parameters: map[string]any{"ignored": strings.Repeat("x", 8192)}}
	withTool, err := prompt.Measure("", history, []model.ToolInfo{def})
	if err != nil || withTool.Tokens-got.Tokens != 7 {
		t.Fatalf("tool estimate = %+v: %v", withTool, err)
	}
}
