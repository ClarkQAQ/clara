package prompt_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

type recordingSummaryModel struct {
	model.LanguageModel
	generate func(model.Call) (*model.Response, error)
}

func (m recordingSummaryModel) Generate(_ context.Context, call model.Call) (*model.Response, error) {
	return m.generate(call)
}

func TestSummarySystemSeparatesRequestBudget(t *testing.T) {
	history := []model.Message{submission("request")}
	c := prompt.Compactor{BudgetBytes: 800, SummarySystem: new("common")}
	stop := errors.New("summary started")
	m := recordingSummaryModel{generate: func(call model.Call) (*model.Response, error) {
		if call.Prompt[0].Role != model.MessageRoleDeveloper || windowText(call.Prompt[:1]) != "common\n" {
			t.Fatal("summary did not receive its own developer prefix")
		}
		return nil, stop
	}}
	if _, err := c.Fit(t.Context(), m, strings.Repeat("agent", 200), history, nil); !errors.Is(err, stop) {
		t.Fatal("foreground budget omitted Agent instructions", err)
	}
	c.SummarySystem = new(strings.Repeat("common", 200))
	if _, err := c.Fit(t.Context(), m, "", history, nil); err != nil {
		t.Fatal("summary prefix counted toward foreground budget", err)
	}
}

func TestCompactionActivity(t *testing.T) {
	var activity []bool
	c := prompt.Compactor{OnCompaction: func(active bool) { activity = append(activity, active) }}
	m := recordingSummaryModel{generate: func(model.Call) (*model.Response, error) {
		if !reflect.DeepEqual(activity, []bool{true}) {
			t.Fatalf("summary started without activity: %v", activity)
		}
		return nil, errors.New("summary failed")
	}}
	history := []model.Message{submission("original")}
	if _, err := c.Fit(t.Context(), m, "", history, nil); err != nil || len(activity) != 0 {
		t.Fatalf("budget check emitted activity: %v, %v", activity, err)
	}
	c.Force = true
	if _, err := c.Fit(t.Context(), m, "", history, nil); err == nil || !reflect.DeepEqual(activity, []bool{true, false}) {
		t.Fatalf("failed compaction left activity open: %v, %v", activity, err)
	}
}

func TestCompactionPendingInputAndThresholds(t *testing.T) {
	pending := submission("unsent " + strings.Repeat("A", 10_000))
	history := []model.Message{submission("original"), pending}
	compactor := prompt.Compactor{BudgetBytes: 800, PendingFrom: new(1)}
	out, err := compactor.Fit(t.Context(), nil, "", history, nil)
	if err == nil || !strings.Contains(err.Error(), "model is required") || out != nil {
		t.Fatal("unsent input did not count toward the byte trigger", err)
	}
	compactor = prompt.Compactor{
		BudgetTokens:        20000,
		Policy:              &prompt.CompactionPolicy{ReserveTokens: 19911, KeepRecentTokens: 100},
		ActiveContextTokens: new(int64(30)),
		PendingFrom:         new(1),
		Assemble: func([]model.Message) ([]model.Message, error) {
			return nil, errors.New("unexpected full history scan")
		},
	}
	out, err = compactor.Fit(t.Context(), nil, "", history, nil)
	if err != nil || out != nil {
		t.Fatal("re-estimated an authoritative token count", err)
	}
	compactor.Assemble = nil
	compactor.ActiveContextTokens = new(int64(20001))
	var request model.Call
	m := summaryModel{input: &request, response: &model.Response{FinishReason: model.FinishReasonStop, Content: model.ResponseContent{model.TextContent{Text: "handoff"}}}}
	out, err = compactor.Fit(t.Context(), m, "", history, nil)
	if err != nil || len(out) != 3 || !reflect.DeepEqual(out[2], pending) || out[1].Metadata.Kind != "handoff" ||
		len(request.Prompt) != 2 || strings.Contains(windowText(request.Prompt), "unsent") {
		t.Fatal("pending input leaked into the summary or moved ahead of the handoff", err)
	}
}

func TestSummaryRetryPrunesPairedToolsOnlyInRequest(t *testing.T) {
	call := model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: "a", ToolName: "read"}, model.ToolCallPart{ToolCallID: "b", ToolName: "read"},
	}}
	result := func(id string) model.Message {
		return model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{
			model.ToolResultPart{ToolCallID: id, Output: model.ToolResultOutputContentText{Text: "result " + id}},
		}}
	}
	history := []model.Message{call, result("b"), result("a"), submission("recent")}
	overflow := &model.ProviderError{ContextTooLargeErr: true, StatusCode: 503}
	transient := &model.ProviderError{StatusCode: 503, ResponseHeaders: map[string]string{"retry-after-ms": "1"}}
	attempts := 0
	m := recordingSummaryModel{generate: func(request model.Call) (*model.Response, error) {
		attempts++
		if attempts == 1 {
			if len(request.Prompt) != 6 || request.Prompt[1].Role != model.MessageRoleAssistant {
				t.Fatal("tools missing before overflow")
			}
			return nil, overflow
		}
		if len(request.Prompt) != 3 || request.Prompt[0].Role != model.MessageRoleDeveloper ||
			windowText(request.Prompt[1:2]) != "recent\n" || request.Prompt[2].Role != model.MessageRoleUser {
			t.Fatal("unpaired tools or missing instructions after overflow")
		}
		if attempts == 2 {
			return nil, transient
		}
		return &model.Response{FinishReason: model.FinishReasonStop, Content: model.ResponseContent{
			model.TextContent{Text: "first"}, model.TextContent{Text: "second"},
		}}, nil
	}}
	out, err := (prompt.Compactor{Force: true}).Fit(t.Context(), m, "policy", history, nil)
	if err != nil || attempts != 3 || len(out) != 2 || !strings.Contains(windowText(out), "first\nsecond") ||
		!reflect.DeepEqual(history[:3], []model.Message{call, result("b"), result("a")}) {
		t.Fatal("did not recover without changing history", attempts, err)
	}
}

func TestSummaryErrorsPreserveOriginalHistory(t *testing.T) {
	user := submission("recent")
	overflow := &model.ProviderError{ContextTooLargeErr: true}
	transient := &model.ProviderError{StatusCode: 503, ResponseHeaders: map[string]string{"retry-after-ms": "1"}}
	for _, tc := range []struct {
		name     string
		err      error
		response *model.Response
		attempts int
	}{
		{"last real item cannot be removed", overflow, nil, 1},
		{"auth", &model.ProviderError{StatusCode: 401}, nil, 1},
		{"bounded retry", transient, nil, 4},
		{"output limit", nil, &model.Response{FinishReason: model.FinishReasonLength, Content: model.ResponseContent{model.TextContent{Text: "partial"}}}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempts := 0
			m := recordingSummaryModel{generate: func(model.Call) (*model.Response, error) {
				attempts++
				return tc.response, tc.err
			}}
			out, err := (prompt.Compactor{Force: true}).Fit(t.Context(), m, "policy", []model.Message{user}, nil)
			if err == nil || out != nil || attempts != tc.attempts || tc.err != nil && !errors.Is(err, tc.err) {
				t.Fatal("incorrect retry or rollback", attempts, err)
			}
			if tc.response != nil && !strings.Contains(err.Error(), "output token limit") {
				t.Fatal("missing truncation cause", err)
			}
		})
	}
}

func TestSummaryCancellationInterruptsBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered := make(chan struct{})
	m := recordingSummaryModel{generate: func(model.Call) (*model.Response, error) {
		close(entered)
		return nil, &model.ProviderError{StatusCode: 503}
	}}
	done := make(chan error, 1)
	go func() {
		_, err := (prompt.Compactor{Force: true}).Fit(ctx, m, "", []model.Message{submission("recent")}, nil)
		done <- err
	}()
	<-entered
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal("summary backoff ignored cancellation", err)
	}
}

func TestCodeModeHandoffSurvivesCompaction(t *testing.T) {
	history := []model.Message{
		submission("discard earlier task"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
			model.ToolCallPart{ToolName: "handoff", ToolCallID: "earlier", Input: "{}"},
			model.ToolCallPart{ToolName: "handoff", ToolCallID: "later", Input: "{}"},
			model.ToolCallPart{ToolName: "read", ToolCallID: "last", Input: "{}"},
		}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{
			model.ToolResultPart{ToolCallID: "earlier", ClientMetadata: `{"handoff":"discard this handoff"}`, Output: model.ToolResultOutputContentText{Text: "first"}},
			model.ToolResultPart{ToolCallID: "later", ClientMetadata: `{"handoff":"current task"}`, Output: model.ToolResultOutputContentText{Text: "second"}},
		}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{
			model.ToolResultPart{ToolCallID: "last", Output: model.ToolResultOutputContentText{Text: "discard same round"}},
		}},
		submission("queued message"),
	}
	projected := core.HandoffMessages(history)
	if len(projected) != 2 || strings.Contains(windowText(projected), "discard") {
		t.Fatalf("projection %v", projected)
	}
	var request model.Call
	m := summaryModel{input: &request, response: &model.Response{FinishReason: model.FinishReasonStop, Content: model.ResponseContent{model.TextContent{Text: "progress"}}}}
	out, err := (prompt.Compactor{Force: true, PendingFrom: new(4)}).Fit(t.Context(), m, "", history, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, messages := range [][]model.Message{out, request.Prompt} {
		if text := windowText(messages); strings.Contains(text, "discard") || strings.Count(text, "current task") != 1 {
			t.Fatal(text)
		}
	}
	if strings.Contains(windowText(request.Prompt), "queued message") || strings.Count(windowText(out), "queued message") != 1 {
		t.Fatal("steering crossed the compaction boundary")
	}
}

func TestCompactionMeasuresOnlyVisibleDeclarations(t *testing.T) {
	history := []model.Message{submission("original")}
	items := []core.AgentTool{namedTool("read")}
	estimate, err := prompt.Measure("", history, core.CodeModeDefinitions(items))
	if err != nil {
		t.Fatal(err)
	}
	for i := range 100 {
		items = append(items, namedTool(strings.Repeat("x", i+1)))
	}
	c := prompt.Compactor{BudgetBytes: estimate.Bytes + 1}
	if out, err := c.Fit(t.Context(), nil, "", history, items); err != nil || out != nil {
		t.Fatalf("hidden schemas triggered compaction: %v, %v", out, err)
	}
	c.BudgetBytes = estimate.Bytes - 1
	if _, err := c.Fit(t.Context(), nil, "", history, items); err == nil || !strings.Contains(err.Error(), "model is required") {
		t.Fatalf("failed to count Code Mode declarations: %v", err)
	}
}
