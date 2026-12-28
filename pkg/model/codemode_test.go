package model

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestProjectScriptResumesAfterCompaction(t *testing.T) {
	call := Message{Role: MessageRoleAssistant, Content: []MessagePart{
		ToolCallPart{ToolCallID: "local", ToolName: "codemode", Input: "return run()"},
	}}
	result := func(id, metadata string, output ToolResultOutputContent) Message {
		return Message{Role: MessageRoleTool, Content: []MessagePart{
			ToolResultPart{ToolCallID: id, ClientMetadata: metadata, Output: output},
		}}
	}
	const resumed = `{"script_resumed":true}`
	image := ToolResultOutputContentMedia{Text: "preview", MediaType: "image/png", Data: "YQ=="}
	failure := ToolResultOutputContentError{Error: errors.New("script failed")}
	history := []Message{
		call, result("local", resumed, image),
		call, result("local", resumed, failure),
		NewUserMessage("next"),
	}
	got := ProjectScriptResumes(history)
	if len(got) != 3 || !reflect.DeepEqual(got[2], history[4]) || !reflect.DeepEqual(ProjectScriptResumes(got), got) {
		t.Fatal("continuations changed the following message or were projected twice")
	}
	for i, want := range []string{"preview", "script failed"} {
		text, ok := AsMessagePart[TextPart](got[i].Content[0])
		if !ok || got[i].Role != MessageRoleUser || !strings.Contains(text.Text, "return run()") || !strings.Contains(text.Text, want) {
			t.Fatalf("lost source or output for continuation %d", i)
		}
	}
	file, ok := AsMessagePart[FilePart](got[0].Content[1])
	if !ok || file.MediaType != image.MediaType || string(file.Data) != "a" {
		t.Fatal("lost resumed image")
	}
	for _, other := range []Message{
		result("another", resumed, image),
		result("local", `{"script_resumed":false}`, image),
		result("local", `{"script_store":{"script_resumed":true}}`, image),
		result("local", `{"script_resumed":true`, image),
	} {
		pair := []Message{call, other}
		if !reflect.DeepEqual(ProjectScriptResumes(pair), pair) {
			t.Fatal("changed a pair without a matching continuation")
		}
	}
}
