package tooltest

import (
	"clara/pkg/model"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"testing"
)

func Call(t *testing.T, tool model.AgentTool, input any) model.ToolResponse {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	result, err := tool.Run(t.Context(), model.ToolCall{Input: string(body)})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

type ScriptModel struct {
	model.LanguageModel
	Respond func(context.Context, model.Call) (model.StreamResponse, error)
}

func (ScriptModel) Provider() string { return "test" }
func (ScriptModel) Model() string    { return "subagent" }

func (m ScriptModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	return m.Respond(ctx, call)
}

func ToolCall(name, input string) (model.StreamResponse, error) {
	return slices.Values([]model.StreamPart{
		{Type: model.StreamPartTypeToolCall, ID: "fixture", ToolCallName: name, ToolCallInput: input},
		{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
	}), nil
}

type TextModel struct {
	model.LanguageModel
	Reply func(context.Context, model.Call) (string, error)
}

func (m TextModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	text, err := m.Reply(ctx, call)
	if err != nil {
		return nil, err
	}
	return slices.Values([]model.StreamPart{
		{Type: model.StreamPartTypeTextStart, ID: "answer"},
		{Type: model.StreamPartTypeTextDelta, ID: "answer", Delta: text},
		{Type: model.StreamPartTypeTextEnd, ID: "answer"},
		{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonStop},
	}), nil
}

type Store map[string]string

func (s Store) Put(_ context.Context, text string) (string, error) {
	ref := strconv.Itoa(len(s))
	s[ref] = text
	return ref, nil
}
func (s Store) Get(_ context.Context, ref string) (string, error) {
	v, ok := s[ref]
	if !ok {
		return "", errors.New("result not found")
	}
	return v, nil
}
