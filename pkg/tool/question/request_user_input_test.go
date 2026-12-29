package question

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"clara/pkg/core"
	"clara/pkg/model"
	toolapi "clara/pkg/tool"
	"clara/pkg/tool/internal/tooltest"
)

func TestQuestionBatchPausesAndResumesScript(t *testing.T) {
	const code = `const [answers] = await Promise.all([
		tools.clara__question__ask({questions:[{id:"one",text:"Language?"}]}),
		tools.clara__question__ask_async({questions:[{id:"two",text:"Anything else?"}]})
	])
	await tools.write({answer:answers[0].answer})`
	var answers []string
	write := toolapi.Func(toolapi.Definition{Name: "write", Effects: []toolapi.Effect{toolapi.EffectWrite}}, func(_ context.Context, in struct {
		Answer string `json:"answer"`
	}) (toolapi.Result, error) {
		answers = append(answers, in.Answer)
		return toolapi.TextResult("done"), nil
	})
	requests := 0
	language := tooltest.ScriptModel{Respond: func(ctx context.Context, call model.Call) (model.StreamResponse, error) {
		requests++
		if requests == 1 {
			for _, tool := range call.Tools {
				if IsTool(tool.GetName()) {
					t.Errorf("unexpected direct tool %s", tool.GetName())
				}
			}
			return slices.Values([]model.StreamPart{
				{Type: model.StreamPartTypeToolCall, ID: "ask", ToolCallName: "codemode", ToolCallInput: code},
				{Type: model.StreamPartTypeToolCall, ID: "early", ToolCallName: "write", ToolCallInput: `{"answer":"premature"}`},
				{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			}), nil
		}
		return tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return "done", nil }}.Stream(ctx, call)
	}}
	engine := core.NewAgent(language, core.WithTools(append(Tools(), write)...))
	var pending json.RawMessage
	mode := &core.CodeMode{Save: func(_ context.Context, data json.RawMessage) error {
		pending = data
		return nil
	}}
	call := core.AgentStreamCall{CodeMode: mode, Prompt: "Choose a language.", FollowUp: func() []model.Message {
		t.Error("continued before an answer")
		return nil
	}}
	Bind(&call)
	first, err := engine.Stream(t.Context(), call)
	if err != nil {
		t.Fatal(err)
	}
	batch := Collect(first.Messages)
	if batch == nil || !batch.Sync || len(batch.Questions) != 2 || requests != 1 || len(answers) != 0 {
		t.Fatalf("batch %+v, requests %d, writes %v", batch, requests, answers)
	}
	retry := core.AgentStreamCall{Prompt: call.Prompt, CodeMode: &core.CodeMode{Pending: pending}, FollowUp: call.FollowUp}
	Bind(&retry)
	restored, err := engine.Stream(t.Context(), retry)
	if err != nil {
		t.Fatal(err)
	}
	if got := Collect(restored.Messages); got == nil || got.ID != batch.ID || requests != 1 {
		t.Fatalf("restored batch %+v, requests %d", got, requests)
	}
	reply := batch.Answer(map[string]string{batch.Questions[0].ID: "Go"})
	next := core.AgentStreamCall{Messages: append(restored.Messages, reply)}
	Bind(&next)
	if _, err := engine.Stream(t.Context(), next); err != nil || requests != 2 || !slices.Equal(answers, []string{"Go"}) {
		t.Fatalf("requests %d, writes %v, err %v", requests, answers, err)
	}
}

func TestQuestionReceiptsAndOrderedAnswers(t *testing.T) {
	for _, ask := range Tools() {
		name := ask.Info().Name
		t.Run(name, func(t *testing.T) {
			call := model.ToolCall{ID: "ask", Name: name, Input: `{"questions":[{"id":"one","question":"Language?","options":[{"label":"Go","description":"Golang"},"Rust"]},{"id":"two","text":"Skip?"},{"id":"three","text":"Why?"}]}`}
			result, err := ask.Run(t.Context(), call)
			var receipt questionReceipt
			if err != nil || result.IsError || result.StopTurn != (name == Ask) || json.Unmarshal([]byte(result.Content), &receipt) != nil || receipt.Status != "posted" || receipt.ID == "" {
				t.Fatalf("receipt %+v %v", result, err)
			}
			batch := Collect([]model.Message{
				{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: call.ID, ToolName: name, Input: call.Input}}},
				{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: call.ID, Output: &model.ToolResultOutputContentText{Text: result.Content}}}},
			})
			if batch == nil || batch.ID != receipt.ID || batch.Sync != result.StopTurn || len(batch.Questions) != 3 || !strings.Contains(batch.Display(), "Go — Golang") {
				t.Fatalf("group %+v", batch)
			}
			r := batch.Replies(map[string]string{"three": "a\n<b>", "one": "Go"})
			if len(r) != 2 || r[0].Question != "Language?" || r[1].QuestionItemID != ItemID(name, receipt.ID, 2) || r.Display() != "> Language?\nGo\n\n> Why?\na\n<b>" || ParseReplies(r.ModelText()).Display() != r.Display() {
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
