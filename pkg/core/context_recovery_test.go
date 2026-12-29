package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"testing"

	"clara/pkg/model"
)

func TestRecoverContextBeforeCommittingStep(t *testing.T) {
	for _, failure := range []string{"opening", "stream", "length"} {
		t.Run(failure, func(t *testing.T) {
			var opens, writes, resets, finishes, histories, steers int
			var steps, prepared []int
			overflow := &ProviderError{ContextTooLargeErr: true}
			language := streamAttemptModel{open: func() (StreamResponse, error) {
				opens++
				switch opens {
				case 1:
					return streamParts(
						StreamPart{Type: StreamPartTypeToolCall, ID: "one", ToolCallName: "write", ToolCallInput: "{}"},
						StreamPart{Type: StreamPartTypeFinish, FinishReason: FinishReasonToolCalls},
					), nil
				case 2:
					if failure == "opening" {
						return nil, fmt.Errorf("wrapped: %w", overflow)
					}
					end := StreamPart{Type: StreamPartTypeError, Error: overflow}
					if failure == "length" {
						end = StreamPart{Type: StreamPartTypeFinish, FinishReason: FinishReasonLength, Usage: Usage{OutputTokens: 24, TotalTokens: 124}}
					}
					return streamParts(
						StreamPart{Type: StreamPartTypeTextStart, ID: "text"},
						StreamPart{Type: StreamPartTypeTextDelta, ID: "text", Delta: "discard"},
						StreamPart{Type: StreamPartTypeTextEnd, ID: "text"},
						StreamPart{Type: StreamPartTypeToolCall, ID: "two", ToolCallName: "write", ToolCallInput: "{}"},
						end,
					), nil
				case 3:
					if histories != 1 {
						t.Fatal("replacement request started before the history checkpoint")
					}
					return streamParts(
						StreamPart{Type: model.StreamPartTypeContent, Content: TextContent{Text: "done"}},
						StreamPart{Type: StreamPartTypeFinish, FinishReason: FinishReasonStop, Usage: Usage{TotalTokens: 40}},
					), nil
				default:
					return nil, errors.New("unexpected model request")
				}
			}}
			write := NewAgentTool("write", "", func(context.Context, struct{}, ToolCall) (ToolResponse, error) {
				writes++
				return NewTextResponse("saved"), nil
			})
			result, err := NewAgent(language, WithTools(write), WithMaxSteps(2)).Stream(t.Context(), AgentStreamCall{
				Prompt: "go",
				PrepareStep: func(ctx context.Context, step PrepareStepFunctionOptions) (context.Context, PrepareStepResult, error) {
					prepared = append(prepared, step.StepNumber)
					out := PrepareStepResult{ContextWindow: 1000, MaxOutputTokens: 25}
					if step.RecoverContext {
						if len(step.Steps) != 1 || len(step.Messages) != 3 || step.Messages[2].Role != MessageRoleTool {
							t.Fatalf("bad recovery context: %+v", step.Messages)
						}
						out.History = []Message{NewUserMessage("file already saved")}
					}
					return ctx, out, nil
				},
				OnStepStart:    func(step int) error { steps = append(steps, step); return nil },
				OnStreamFinish: func(Usage, FinishReason, ProviderMetadata) error { finishes++; return nil },
				OnTextDelta:    func(string, string) error { return nil },
				OnStreamReset:  func() error { resets++; return nil },
				OnHistory:      func([]Message) error { histories++; return nil },
				Steer:          func() []Message { steers++; return nil },
				OnModelError:   func(err error, _ bool) { t.Fatalf("unexpected terminal error: %v", err) },
			})
			if err != nil || opens != 3 || writes != 1 || histories != 1 || finishes != 2 || steers != 3 ||
				!slices.Equal(steps, []int{0, 1}) || !slices.Equal(prepared, []int{0, 1, 1}) {
				t.Fatalf("err=%v opens=%d writes=%d histories=%d finishes=%d steers=%d steps=%v prepares=%v", err, opens, writes, histories, finishes, steers, steps, prepared)
			}
			if (failure == "opening" && resets != 0) || (failure != "opening" && resets != 1) ||
				len(result.Messages) != 2 || result.Response.Content.Text() != "done" || len(result.Steps) != 2 {
				t.Fatalf("resets=%d result=%+v", resets, result)
			}
			if failure == "length" && result.TotalUsage.TotalTokens != 164 {
				t.Fatalf("lost discarded request usage: %+v", result.TotalUsage)
			}
		})
	}
}

func TestRecoverContextBoundaries(t *testing.T) {
	plain := errors.New("Prompt is too long: maximum context length is 4096")
	rateLimit := &ProviderError{StatusCode: 429, Message: plain.Error()}
	overflow := &ProviderError{ContextTooLargeErr: true}
	length := StreamPart{Type: StreamPartTypeFinish, FinishReason: FinishReasonLength}
	delta := StreamPart{Type: StreamPartTypeTextDelta, Delta: "visible"}
	for _, tc := range []struct {
		name           string
		window, output int64
		usage          Usage
		before         []StreamPart
		end            StreamPart
		noHistory      bool
		wantRecover    bool
		wantErr        error
	}{
		{name: "no opt in", end: StreamPart{Type: StreamPartTypeError, Error: overflow}, wantErr: overflow},
		{name: "empty replacement", window: 100, end: StreamPart{Type: StreamPartTypeError, Error: overflow}, noHistory: true, wantRecover: true, wantErr: overflow},
		{name: "unstructured provider rejection", window: 100, end: StreamPart{Type: StreamPartTypeError, Error: plain}, wantRecover: true, wantErr: plain},
		{name: "rate limited", window: 100, end: StreamPart{Type: StreamPartTypeError, Error: rateLimit}, wantErr: rateLimit},
		{name: "repeated overflow", window: 100, end: StreamPart{Type: StreamPartTypeError, Error: overflow}, wantRecover: true, wantErr: overflow},
		{name: "actual output cap", window: 100, output: 20, usage: Usage{OutputTokens: 20}, end: length, wantErr: ErrOutputTruncated},
		{name: "one below cap", window: 100, output: 20, usage: Usage{OutputTokens: 19}, end: length, wantRecover: true, wantErr: ErrOutputTruncated},
		{name: "zero output full input", window: 1000, usage: Usage{InputTokens: 90, CacheReadTokens: 900}, end: length, wantRecover: true, wantErr: ErrOutputTruncated},
		{name: "zero output below window", window: 1000, usage: Usage{InputTokens: 89, CacheReadTokens: 900}, end: length, wantErr: ErrOutputTruncated},
		{name: "completed over window", window: 100, usage: Usage{InputTokens: 121}, end: StreamPart{Type: StreamPartTypeFinish, FinishReason: FinishReasonStop}},
		{name: "published", window: 100, output: 20, before: []StreamPart{delta}, end: length, wantErr: ErrOutputTruncated},
		{name: "provider tool", window: 100, output: 20, before: []StreamPart{{Type: StreamPartTypeToolCall, ProviderExecuted: true}}, end: length, wantErr: ErrOutputTruncated},
		{name: "provider tool overflow", window: 100, before: []StreamPart{{Type: StreamPartTypeToolCall, ProviderExecuted: true}}, end: StreamPart{Type: StreamPartTypeError, Error: overflow}, wantErr: overflow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests, recoveries int
			language := streamAttemptModel{open: func() (StreamResponse, error) {
				requests++
				if requests > 2 {
					return nil, errors.New("repeated recovery")
				}
				end := tc.end
				end.Usage = tc.usage
				return streamParts(append(tc.before, end)...), nil
			}}
			result, err := NewAgent(language).Stream(t.Context(), AgentStreamCall{
				Prompt: "go",
				PrepareStep: func(ctx context.Context, step PrepareStepFunctionOptions) (context.Context, PrepareStepResult, error) {
					out := PrepareStepResult{ContextWindow: tc.window, MaxOutputTokens: tc.output}
					if step.RecoverContext {
						recoveries++
						if !tc.noHistory {
							out.History = []Message{NewUserMessage("summary")}
						}
					}
					return ctx, out, nil
				},
				OnTextDelta: func(string, string) error { return nil },
			})
			if err == nil {
				err = result.CompletionError()
			}
			wantRequests := 1
			if tc.wantRecover && !tc.noHistory {
				wantRequests++
			}
			if !errors.Is(err, tc.wantErr) || requests != wantRequests || recoveries > 1 || (recoveries == 1) != tc.wantRecover {
				t.Fatalf("err=%v requests=%d recoveries=%d", err, requests, recoveries)
			}
		})
	}
}

func TestRecordUsageBeforeToolDispatch(t *testing.T) {
	for _, failure := range []string{"", "record", "invalid JSON", "save"} {
		t.Run(failure, func(t *testing.T) {
			language := &scriptModel{steps: []ToolCallContent{{ToolCallID: "one", ToolName: "write", Input: "{}"}}}
			var saves, records, writes int
			write := NewAgentTool("write", "", func(context.Context, struct{}, ToolCall) (ToolResponse, error) {
				if saves != 1 || records != 1 {
					t.Errorf("tool dispatched before checkpoint: saves=%d records=%d", saves, records)
				}
				writes++
				return NewTextResponse("saved"), nil
			})
			storageError := &ProviderError{ContextTooLargeErr: true}
			_, err := NewAgent(language, WithTools(write)).Stream(t.Context(), AgentStreamCall{
				Prompt: "go",
				PrepareStep: func(ctx context.Context, step PrepareStepFunctionOptions) (context.Context, PrepareStepResult, error) {
					if step.RecoverContext || step.StepNumber > 0 && string(step.ContextState) != "1" {
						t.Fatalf("unexpected state: %+v", step)
					}
					return ctx, PrepareStepResult{ContextWindow: 100, RecordUsage: func(Usage) (json.RawMessage, error) {
						records++
						switch failure {
						case "record":
							return nil, storageError
						case "invalid JSON":
							return json.RawMessage("{"), nil
						default:
							return json.Marshal(records)
						}
					}}, nil
				},
				OnContextState: func(state json.RawMessage) error {
					saves++
					state[0] = 'x'
					if failure == "save" {
						return storageError
					}
					return nil
				},
			})
			if failure == "" {
				if err != nil || records != 2 || saves != 2 || writes != 1 {
					t.Fatalf("err=%v records=%d saves=%d writes=%d", err, records, saves, writes)
				}
			} else if err == nil || len(language.calls) != 1 || records != 1 || writes != 0 {
				t.Fatalf("err=%v calls=%d records=%d writes=%d", err, len(language.calls), records, writes)
			}
		})
	}
}

type generateOverflowModel struct {
	model.LanguageModel
	calls []model.Call
}

func (m *generateOverflowModel) Generate(_ context.Context, call model.Call) (*Response, error) {
	m.calls = append(m.calls, call)
	if len(m.calls) == 1 {
		return &Response{FinishReason: FinishReasonLength, Usage: Usage{OutputTokens: 20}}, nil
	}
	return &Response{FinishReason: FinishReasonStop}, nil
}

func TestRecoverContextGenerateRespectsRequestedOutput(t *testing.T) {
	for _, limit := range []int64{20, 21} {
		language := &generateOverflowModel{}
		result, err := NewAgent(language).Generate(t.Context(), AgentCall{
			Prompt:          "original",
			MaxOutputTokens: &limit,
			PrepareStep: func(ctx context.Context, step PrepareStepFunctionOptions) (context.Context, PrepareStepResult, error) {
				out := PrepareStepResult{ContextWindow: 100, MaxOutputTokens: 30}
				if step.RecoverContext {
					out.History = []Message{NewUserMessage("replacement")}
				}
				return ctx, out, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if limit == 20 {
			if len(language.calls) != 1 || !errors.Is(result.CompletionError(), ErrOutputTruncated) {
				t.Fatal("retried despite reaching the requested output limit")
			}
		} else if len(language.calls) != 2 || result.CompletionError() != nil ||
			language.calls[1].Prompt[0].Content[0].(model.TextPart).Text != "replacement" {
			t.Fatal("expected a compacted request after early truncation")
		}
	}
}

func TestRecoverContextPreparationFailure(t *testing.T) {
	overflow := &ProviderError{ContextTooLargeErr: true, Message: "original rejection"}
	for _, failure := range []error{errors.New("summary unavailable"), context.Canceled} {
		t.Run(failure.Error(), func(t *testing.T) {
			var opens, reports int
			language := streamAttemptModel{open: func() (StreamResponse, error) { opens++; return nil, overflow }}
			_, err := NewAgent(language).Stream(t.Context(), AgentStreamCall{
				Prompt: "go",
				PrepareStep: func(ctx context.Context, step PrepareStepFunctionOptions) (context.Context, PrepareStepResult, error) {
					if step.RecoverContext {
						return ctx, PrepareStepResult{}, failure
					}
					return ctx, PrepareStepResult{ContextWindow: 100}, nil
				},
				OnModelError: func(err error, replayable bool) {
					reports++
					if !replayable || !errors.Is(err, overflow) || !errors.Is(err, failure) {
						t.Fatalf("replayable=%v error=%v", replayable, err)
					}
				},
			})
			wantReports := 1
			if errors.Is(failure, context.Canceled) {
				wantReports = 0
			}
			if opens != 1 || !errors.Is(err, failure) || errors.Is(err, overflow) != (wantReports == 1) || reports != wantReports {
				t.Fatalf("opens=%d reports=%d error=%v", opens, reports, err)
			}
		})
	}
}

func TestRecoverContextSkipsTransportRetry(t *testing.T) {
	err := &url.Error{Op: "POST", URL: "https://example.test", Err: errors.New("prompt too long")}
	if isRetryableError(err) || !(recoveryLimits{window: 100}).recoverable(err) {
		t.Fatal("an overflow wrapped by an HTTP client must go straight to compaction")
	}
}

func TestOverflowAfterBlockingCompactionDoesNotSummarizeAgain(t *testing.T) {
	overflow := &ProviderError{ContextTooLargeErr: true}
	var prepares, opens int
	language := streamAttemptModel{open: func() (StreamResponse, error) { opens++; return nil, overflow }}
	_, err := NewAgent(language).Stream(t.Context(), AgentStreamCall{
		Prompt: "next",
		PrepareStep: func(ctx context.Context, step PrepareStepFunctionOptions) (context.Context, PrepareStepResult, error) {
			prepares++
			return ctx, PrepareStepResult{History: step.Messages, ContextWindow: 1000, Compacted: true}, nil
		},
	})
	if !errors.Is(err, overflow) || opens != 1 || prepares != 1 {
		t.Fatalf("opens=%d prepares=%d err=%v", opens, prepares, err)
	}
}
