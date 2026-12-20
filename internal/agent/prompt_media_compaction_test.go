package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"clara/internal/db/ent"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestCompactionDescribesMediaAndKeepsPendingInput(t *testing.T) {
	const imageData = "media-bytes"
	old := model.NewUserMessage("old input", model.FilePart{Filename: "old.png", Data: []byte(imageData), MediaType: "image/png"})
	assistant := model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: "preview", ToolName: "image_view", Input: "{}"},
	}}
	result := model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{
		model.ToolResultPart{ToolCallID: "preview", Output: model.ToolResultOutputContentMedia{Data: imageData, MediaType: "image/png", Text: "image result"}},
	}}
	pending := model.NewUserMessage("pending input", model.FilePart{Filename: "pending.png", Data: []byte(imageData), MediaType: "image/png"})
	history := []model.Message{old, assistant, result, pending}
	snapshot := promptHistoryJSON(t, history)
	assertSummary := func(call model.Call) {
		t.Helper()
		transcript := promptHistoryJSON(t, call.Prompt)
		requirePromptText(t, transcript, "[Attachment: old.png (image/png)]", "[Media: image/png] image result")
		if !demoSummaryRequest(call) || strings.Contains(transcript, imageData) {
			t.Fatalf("invalid summary request: %s", transcript)
		}
		for _, message := range call.Prompt {
			for _, part := range message.Content {
				if _, ok := model.AsMessagePart[model.FilePart](part); ok {
					t.Fatal("summary contains a file")
				}
				if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
					if _, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](result.Output); ok {
						t.Fatal("summary contains media from a tool result")
					}
				}
			}
		}
	}
	lang := mediaCompactionModel{capture: func(call model.Call) {
		assertSummary(call)
		if strings.Contains(promptHistoryJSON(t, call.Prompt), "pending input") {
			t.Fatal("summary includes unsent input")
		}
	}}
	p := requestPrompt{pendingInputs: 1}
	prepared, err := p.prepare(t.Context(), lang, history, prompt.Window{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(prepared.History) != 3 || prepared.History[1].Metadata == nil || prepared.History[1].Metadata.Kind != "handoff" ||
		!reflect.DeepEqual(prepared.History[2], pending) || promptHistoryJSON(t, history) != snapshot {
		t.Fatalf("compaction changed the unsent input or source history: %s", promptHistoryJSON(t, prepared.History))
	}
	s := testService(t)
	s.Model = mediaCompactionModel{capture: assertSummary}
	if _, err := s.compactHistory(t.Context(), &ent.Conversation{AccountID: "one"}, "", history[:3]); err != nil {
		t.Fatal(err)
	}
}

func promptHistoryJSON(t *testing.T, history []model.Message) string {
	t.Helper()
	raw, err := json.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

type mediaCompactionModel struct {
	quietModel
	capture func(model.Call)
}

func (m mediaCompactionModel) Generate(_ context.Context, call model.Call) (*model.Response, error) {
	m.capture(call)
	return demoText("Old conversation summary."), nil
}
