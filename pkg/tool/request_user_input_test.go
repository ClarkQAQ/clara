package tool

import (
	"encoding/json"
	"strings"
	"testing"

	"clara/pkg/model"
)

func TestQuestionReceiptsAndOrderedAnswers(t *testing.T) {
	for _, ask := range QuestionTools() {
		name := ask.Info().Name
		t.Run(name, func(t *testing.T) {
			call := model.ToolCall{ID: "ask", Name: name, Input: `{"questions":[{"id":"one","question":"Language?","options":[{"label":"Go","description":"Golang"},"Rust"]},{"id":"two","text":"Skip?"},{"id":"three","text":"Why?"}]}`}
			result, err := ask.Run(t.Context(), call)
			var receipt questionReceipt
			if err != nil || result.IsError || result.StopTurn != (name == QuestionTool) || json.Unmarshal([]byte(result.Content), &receipt) != nil || receipt.Status != "posted" || receipt.ID == "" {
				t.Fatalf("receipt %+v %v", result, err)
			}
			batch := CollectQuestions([]model.Message{
				{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: call.ID, ToolName: name, Input: call.Input}}},
				{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: call.ID, Output: &model.ToolResultOutputContentText{Text: result.Content}}}},
			})
			if batch == nil || batch.ID != receipt.ID || batch.Sync != result.StopTurn || len(batch.Questions) != 3 || !strings.Contains(batch.Display(), "Go — Golang") {
				t.Fatalf("group %+v", batch)
			}
			r := batch.Replies(map[string]string{"three": "a\n<b>", "one": "Go"})
			if len(r) != 2 || r[0].Question != "Language?" || r[1].QuestionItemID != QuestionItemID(name, receipt.ID, 2) || r.Display() != "> Language?\nGo\n\n> Why?\na\n<b>" || ParseQuestionReplies(r.ModelText()).Display() != r.Display() {
				t.Fatalf("bad reply %s", r.ModelText())
			}
			for _, input := range []string{`{"questions":[{"id":"x","text":"Q"}],"timeout_ms":0}`, `{"questions":[{"id":"x","text":"Q"},{"id":"x","text":"Q"}]}`, `{"questions":[{"id":"x"}]}`} {
				call.Input = input
				if r, err := ask.Run(t.Context(), call); err != nil || !r.IsError || r.StopTurn {
					t.Fatalf("invalid question posted %s %+v %v", input, r, err)
				}
			}
		})
	}
}
