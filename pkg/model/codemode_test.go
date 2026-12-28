package model

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestSplitImageText(t *testing.T) {
	const text = "甲乙"
	for _, tc := range []struct {
		offsets []int
		want    []string
	}{
		{[]int{3, 6}, []string{"甲", "乙", ""}},
		{[]int{0, 0}, []string{"", "", text}},
		{[]int{3, 3}, []string{"甲", "", "乙"}},
		{[]int{0, 3}, []string{"", "甲", "乙"}},
	} {
		if got := SplitImageText(text, tc.offsets, 2); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("offsets %v: got %q, want %q", tc.offsets, got, tc.want)
		}
	}
	for _, offsets := range [][]int{nil, {3}, {-1, 3}, {3, 7}, {6, 3}, {3, 4}} {
		if got := SplitImageText(text, offsets, 2); !reflect.DeepEqual(got, []string{text, "", ""}) {
			t.Errorf("invalid offsets %v: got %q", offsets, got)
		}
	}
}

func TestProjectScriptResumesInterleavedHistory(t *testing.T) {
	media := ToolResultOutputContentMedia{
		Text: "甲乙尾", ImageOffsets: []int{3, 6},
		MediaType: "image/png", Data: "YQ==",
		AdditionalImages: []ToolImage{{MediaType: "image/jpeg", Data: "Yg=="}},
	}
	history := []Message{
		{Role: MessageRoleAssistant, Content: []MessagePart{
			ToolCallPart{ToolCallID: "local", ToolName: "codemode", Input: "run()"},
		}},
		{Role: MessageRoleTool, Content: []MessagePart{
			ToolResultPart{ToolCallID: "local", ClientMetadata: `{"script_resumed":true}`, Output: media},
		}},
	}
	data, err := json.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	var saved []Message
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	got := ProjectScriptResumes(saved)
	want := []MessagePart{
		TextPart{Text: "<codemode_resume>\nrun()\nOutput:\n甲"},
		FilePart{MediaType: "image/png", Data: []byte("a")},
		TextPart{Text: "乙"},
		FilePart{MediaType: "image/jpeg", Data: []byte("b")},
		TextPart{Text: "尾\n</codemode_resume>"},
	}
	if len(got) != 1 || !reflect.DeepEqual(got[0].Content, want) {
		t.Fatalf("resumed output %v", got)
	}
}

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
	image := ToolResultOutputContentMedia{Text: "preview", MediaType: "image/png", Data: "YQ==",
		AdditionalImages: []ToolImage{{MediaType: "image/jpeg", Data: "Yg=="}}}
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
	if len(got[0].Content) != 3 {
		t.Fatal("lost resumed images")
	}
	for i, want := range image.Parts() {
		file, ok := AsMessagePart[FilePart](got[0].Content[i+1])
		if !ok || file.MediaType != want.MediaType || string(file.Data) != []string{"a", "b"}[i] {
			t.Fatalf("wrong resumed image %d", i)
		}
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
