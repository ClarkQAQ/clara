package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"

	"clara/pkg/model"
)

type suggestionModel struct {
	LanguageModel
	stream   func(context.Context, Call) (StreamResponse, error)
	generate func(context.Context, Call) (*Response, error)
}

func (m suggestionModel) Stream(ctx context.Context, call Call) (StreamResponse, error) {
	return m.stream(ctx, call)
}

func (m suggestionModel) Generate(ctx context.Context, call Call) (*Response, error) {
	return m.generate(ctx, call)
}

func TestSuggestionSourcePreservesFinalAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var opens, predictions, records int
		var main, predicted Call
		usage := Usage{InputTokens: 5, CacheReadTokens: 400, CacheReadReported: true}
		last := suggestionModel{
			stream: func(ctx context.Context, call Call) (StreamResponse, error) {
				if model.IsSuggestion(ctx) {
					t.Fatal("marked foreground call as a prediction")
				}
				main = call
				return responseStream(&Response{FinishReason: FinishReasonStop, Content: ResponseContent{
					TextContent{Text: "Done.", ProviderMetadata: ProviderMetadata{Phase: "final_answer"}},
				}}), nil
			},
			generate: func(ctx context.Context, call Call) (*Response, error) {
				if !model.IsSuggestion(ctx) {
					t.Fatal("unmarked prediction")
				}
				predictions++
				predicted = call
				return &Response{FinishReason: FinishReasonStop, Usage: usage, Content: ResponseContent{TextContent{Text: "  补上用例  "}}}, nil
			},
		}
		original := suggestionModel{stream: func(context.Context, Call) (StreamResponse, error) {
			return nil, io.ErrUnexpectedEOF
		}}
		var source *SuggestionSource
		key := "original"
		messages := []Message{NewDeveloperMessage("policy"), NewUserMessage("task")}
		result, err := NewAgent(original, WithTools(scriptProbe("read"), scriptProbe("lookup"))).Stream(t.Context(), AgentStreamCall{
			Prompt: "task", MaxRetries: new(1), ProviderOptions: ProviderOptions{PromptCacheKey: &key},
			PrepareStep: func(ctx context.Context, _ PrepareStepFunctionOptions) (context.Context, PrepareStepResult, error) {
				return ctx, PrepareStepResult{Messages: messages, ReasoningEffort: new(model.ReasoningEffortHigh),
					RecordUsage: func(Usage) (json.RawMessage, error) { records++; return nil, nil },
				}, nil
			},
			ModelProvider: func() LanguageModel {
				opens++
				if opens == 1 {
					return original
				}
				return last
			},
			OnSuggestionSource: func(s *SuggestionSource) { source = s },
		})
		if err != nil || source == nil || opens != 2 || predictions != 0 || records != 1 {
			t.Fatalf("source=%v attempts=%d predictions=%d records=%d err=%v", source != nil, opens, predictions, records, err)
		}
		key = "changed"
		messages[0].Content[0] = TextPart{Text: "new policy"}
		result.Messages[len(result.Messages)-1].Content[0] = TextPart{Text: "new reply"}
		text, got, err := source.Predict(t.Context())
		if err != nil || got != usage || text != "补上用例" || predictions != 1 || records != 1 {
			t.Fatalf("%q %+v records=%d predictions=%d err=%v", text, got, records, predictions, err)
		}
		if *predicted.ProviderOptions.PromptCacheKey != "original" || *predicted.ProviderOptions.ReasoningEffort != model.ReasoningEffortHigh ||
			*predicted.ToolChoice != model.ToolChoiceNone || !reflect.DeepEqual(predicted.Tools, main.Tools) || len(predicted.Tools) == 0 || len(predicted.ScriptTools) != 0 {
			t.Fatal("changed model options or tool declarations")
		}
		prompt := predicted.Prompt
		if len(prompt) != 4 || !reflect.DeepEqual(prompt[0], NewDeveloperMessage("policy")) || !reflect.DeepEqual(prompt[1], NewUserMessage("task")) ||
			!reflect.DeepEqual(prompt[2].Content[0], TextPart{Text: "Done.", Phase: "final_answer"}) || prompt[3].Role != MessageRoleUser || !strings.Contains(prompt[3].Content[0].(TextPart).Text, "Predict") {
			t.Fatalf("wrong prediction prefix: %+v", prompt)
		}
		if _, _, err := source.Predict(t.Context()); err == nil || predictions != 1 {
			t.Fatal("reused a consumed prediction")
		}
	})
}

func TestSuggestionSourceUsesLastPreparedStep(t *testing.T) {
	language := &scriptModel{steps: []ToolCallContent{scriptCall("one", "return await tools.lookup({})")}}
	agent := NewAgent(language, WithTools(scriptProbe("lookup")))
	var sources []*SuggestionSource
	overrides := map[string]any{"tool_choice": "required"}
	file := FilePart{Data: []byte("file"), MediaType: "text/plain"}
	text := &TextPart{Text: "summary"}
	_, err := agent.Stream(t.Context(), AgentStreamCall{
		Prompt:          "original input",
		ProviderOptions: ProviderOptions{ExtraBody: overrides},
		PrepareStep: func(ctx context.Context, opts PrepareStepFunctionOptions) (context.Context, PrepareStepResult, error) {
			if len(language.calls) == 0 {
				return ctx, PrepareStepResult{}, nil
			}
			scriptResult(t, opts.Messages, "probe")
			return ctx, PrepareStepResult{Messages: []Message{{Role: MessageRoleUser, Content: []MessagePart{text, file}}}}, nil
		},
		OnSuggestionSource: func(s *SuggestionSource) { sources = append(sources, s) },
	})
	if err != nil || len(sources) != 1 || len(language.calls) != 2 {
		t.Fatalf("sources=%d calls=%d err=%v", len(sources), len(language.calls), err)
	}
	text.Text = "updated"
	file.Data[0] = 'x'
	if _, _, err := sources[0].Predict(t.Context()); err != nil {
		t.Fatal(err)
	}
	call := language.calls[2]
	if len(call.Prompt) != 3 || call.Prompt[0].Content[0].(TextPart).Text != "summary" || string(call.Prompt[0].Content[1].(FilePart).Data) != "file" || call.Prompt[1].Content[0].(TextPart).Text != "done" {
		t.Fatalf("unexpected prediction input: %+v", call.Prompt)
	}
	if call.ProviderOptions.ExtraBody["tool_choice"] != "none" || overrides["tool_choice"] != "required" {
		t.Fatalf("tool choice leaked: %+v %+v", call.ProviderOptions, overrides)
	}
}

func TestSuggestionSnapshotsProviderPrefix(t *testing.T) {
	var prediction Call
	language := suggestionModel{generate: func(_ context.Context, call Call) (*Response, error) {
		prediction = call
		return &Response{FinishReason: FinishReasonStop}, nil
	}}
	policy := "original instructions"
	cache := map[string]any{"type": "ephemeral"}
	options := ProviderOptions{ExtraFields: map[string]any{"cache_control": cache}}
	message := NewUserMessage("hello")
	messageCache := map[string]string{"type": "ephemeral"}
	message.ProviderOptions.ExtraFields = map[string]any{"cache_control": messageCache}
	message.Content = append(message.Content, TextPart{Text: "world", ProviderOptions: options})
	source := newSuggestionSource(language, Call{
		Prompt: Prompt{message}, ProviderOptions: ProviderOptions{Instructions: &policy},
	}, nil, "")
	policy = "changed instructions"
	cache["type"] = "changed"
	messageCache["type"] = "changed"
	delete(options.ExtraFields, "cache_control")
	if _, _, err := source.Predict(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := prediction.Prompt[0]
	wantMessage := map[string]any{"cache_control": map[string]string{"type": "ephemeral"}}
	want := map[string]any{"cache_control": map[string]any{"type": "ephemeral"}}
	if *prediction.ProviderOptions.Instructions != "original instructions" ||
		!reflect.DeepEqual(got.ProviderOptions.ExtraFields, wantMessage) || !reflect.DeepEqual(got.Content[1].Options().ExtraFields, want) {
		t.Fatal("a foreground edit changed the prediction prefix")
	}
}

func TestSuggestionRejectsInvalidResults(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reason  FinishReason
		content ResponseContent
	}{
		{"empty", FinishReasonStop, nil},
		{"null", FinishReasonStop, ResponseContent{TextContent{Text: "null"}}},
		{"alternatives", FinishReasonStop, ResponseContent{TextContent{Text: "a\nb"}}},
		{"incomplete", FinishReasonLength, ResponseContent{TextContent{Text: "partial"}}},
		{"tool", FinishReasonStop, ResponseContent{ToolCallContent{ToolName: "write"}, TextContent{Text: "side effect"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := suggestionModel{generate: func(context.Context, Call) (*Response, error) {
				return &Response{Content: tc.content, FinishReason: tc.reason, Usage: Usage{TotalTokens: 7}}, nil
			}}
			source := newSuggestionSource(m, Call{}, nil, "")
			text, usage, _ := source.Predict(t.Context())
			if text != "" || usage.TotalTokens != 7 {
				t.Fatalf("text=%q usage=%+v", text, usage)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	source := newSuggestionSource(suggestionModel{}, Call{}, nil, "")
	if _, _, err := source.Predict(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
