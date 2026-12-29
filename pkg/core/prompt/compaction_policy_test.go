package prompt

import (
	"context"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"clara/pkg/core"
	"clara/pkg/model"
)

type phaseModel struct {
	model.LanguageModel
	calls   atomic.Int32
	block   chan struct{}
	started chan struct{}
}

func (*phaseModel) Provider() string { return "test" }
func (*phaseModel) Model() string    { return "compact" }
func (m *phaseModel) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	if m.calls.Add(1) == 1 && m.block != nil {
		close(m.started)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-m.block:
		}
	}
	instruction := call.Prompt[len(call.Prompt)-1].Content[0].(model.TextPart).Text
	body := "earlier work"
	if strings.Contains(instruction, "ongoing task") {
		body = "progress in this task"
	}
	return &model.Response{FinishReason: model.FinishReasonStop, Content: model.ResponseContent{model.TextContent{Text: body}}}, nil
}

func phaseHistory() []model.Message {
	return []model.Message{
		model.NewUserMessage("prior task"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "prior answer"}}},
		model.NewUserMessage("preserve this task"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "ok"}}},
		model.NewUserMessage("next input"),
	}
}

func phaseCompactor() Compactor {
	return Compactor{
		Policy:       &CompactionPolicy{ReserveTokens: 100, BackgroundTokens: 200, KeepRecentTokens: 4},
		BudgetTokens: 1000, Background: &BackgroundSummary{}, PendingFrom: new(4),
		Scope: SummaryScope{Conversation: "chat", Branch: "main", Source: "one"},
	}
}

func TestCompactionPhaseBoundaries(t *testing.T) {
	c := Compactor{BudgetTokens: 1 << 20}
	if c.BackgroundThreshold() != 999424 || c.BlockingThreshold() != 1032192 || c.policy().KeepRecentTokens != 20000 {
		t.Fatal("unexpected defaults")
	}
	for _, tc := range []struct {
		tokens, background int64
		starts, blocks     bool
	}{
		{700, 200, false, false}, {701, 200, true, false}, {900, 200, true, false}, {901, 200, false, true},
		{900, 0, false, false}, {901, 0, false, true},
	} {
		c := phaseCompactor()
		c.Policy.BackgroundTokens = tc.background
		c.ActiveContextTokens = &tc.tokens
		m := &phaseModel{}
		got, err := c.Fit(t.Context(), m, "", phaseHistory(), nil)
		started := c.Background.current.Load() != nil
		c.Background.Close()
		if err != nil || (got != nil) != tc.blocks || started != tc.starts {
			t.Fatalf("boundary %+v started=%v blocked=%v err=%v", tc, started, got != nil, err)
		}
	}
}

func TestPendingInputTriggersCompactionAndIsNeverSummarized(t *testing.T) {
	c := phaseCompactor()
	original := phaseHistory()
	original[4] = model.NewUserMessage(strings.Repeat("x", 3604))
	out, err := c.Fit(t.Context(), &phaseModel{}, "", original, nil)
	if err != nil || len(out) != 4 || out[0].Metadata.Kind != "handoff" || !reflect.DeepEqual(out[1:], original[2:]) {
		t.Fatalf("pending input or suffix changed, len=%d err=%v", len(out), err)
	}
}

func TestBackgroundSupersededAtBlockingBoundary(t *testing.T) {
	c := phaseCompactor()
	defer c.Background.Close()
	m := &phaseModel{block: make(chan struct{}), started: make(chan struct{})}
	history := phaseHistory()
	c.ActiveContextTokens = new(int64(701))
	if out, err := c.Fit(t.Context(), m, "", history, nil); err != nil || out != nil {
		t.Fatal(err)
	}
	p := c.Background.current.Load()
	if p == nil {
		t.Fatal("background summary missing")
	}
	// The first generation remains in flight until Close cancels it.
	<-m.started
	if out, err := c.Fit(t.Context(), m, "", history, nil); err != nil || out != nil || c.Background.current.Load() != p {
		t.Fatal("duplicate worker", err)
	}
	*c.ActiveContextTokens = 901
	out, err := c.Fit(t.Context(), m, "", history, nil)
	if err != nil || out == nil || p.Applied() || m.calls.Load() != 2 {
		t.Fatal("foreground did not supersede pending summary", err)
	}
	<-p.Done()
	if p.err == nil {
		t.Fatal("background generation was not canceled")
	}
}

func TestSDKBackgroundSurvivesCompletedTurnAndValidatesPrefix(t *testing.T) {
	c := phaseCompactor()
	c.PendingFrom = nil
	c.ActiveContextTokens = new(int64(702))
	m := &phaseModel{}
	history := phaseHistory()
	step := core.PrepareStepFunctionOptions{Messages: history, Model: m}
	prepare := Prepare(Config{Compact: &c}, nil)
	_, result, err := prepare(t.Context(), step)
	if err != nil || result.History != nil {
		t.Fatal("first request waited for a summary", err)
	}
	p := c.Background.current.Load()
	if p == nil {
		t.Fatal("missing candidate")
	}
	<-p.Done()
	step.ContextState, err = result.RecordUsage(model.Usage{TotalTokens: 400})
	if err != nil {
		t.Fatal(err)
	}
	c.Background.Close()
	c.ActiveContextTokens = nil
	step.Messages = append(history, model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "new answer"}}}, model.NewUserMessage("appended input"))
	for _, stale := range []bool{true, false} {
		c.Background = &BackgroundSummary{}
		original := step.Messages[0]
		if stale {
			step.Messages[0] = model.NewUserMessage("edited")
		}
		_, result, err = Prepare(Config{Compact: &c}, nil)(t.Context(), step)
		if err != nil || (result.History == nil) != stale || m.calls.Load() != 1 {
			t.Fatalf("stale=%v calls=%d error=%v", stale, m.calls.Load(), err)
		}
		if !stale && !reflect.DeepEqual(result.History[1:], step.Messages[2:]) {
			t.Fatal("appended messages lost")
		}
		step.Messages[0] = original
		c.Background.Close()
	}
}

func TestLongTaskCutPreservesParallelResultsAndSteering(t *testing.T) {
	call := func(ids ...string) model.Message {
		m := model.Message{Role: model.MessageRoleAssistant}
		for _, id := range ids {
			m.Content = append(m.Content, model.ToolCallPart{ToolCallID: id, ToolName: "read", Input: "{}"})
		}
		return m
	}
	result := func(id string) model.Message {
		return model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: id, Output: model.ToolResultOutputContentText{Text: "result"}}}}
	}
	steer := model.NewUserMessage("new instructions")
	steer.Metadata = &model.MessageMetadata{Kind: "steering"}
	h := append(phaseHistory()[:3], call("a"), result("a"), call("b", "c"), result("c"), steer, result("b"), steer)
	c := phaseCompactor()
	c.Force = true
	c.PendingFrom = new(len(h) - 1)
	if cut := recentCut(h[:len(h)-1], 0); cut != 5 {
		t.Fatalf("zero retention split the last tool group at %d", cut)
	}
	m := &phaseModel{}
	out, err := c.Fit(t.Context(), m, "", h, nil)
	if err != nil || len(out) != 7 || !reflect.DeepEqual(out[0], h[2]) || !reflect.DeepEqual(out[2:], h[5:]) || !completeTools(out) {
		t.Fatalf("long task lost an input or split a tool group, len=%d err=%v", len(out), err)
	}
	if text := out[1].Content[0].(model.TextPart).Text; !strings.Contains(text, "earlier work") || !strings.Contains(text, "progress in this task") || m.calls.Load() != 2 {
		t.Fatalf("split summary: %q", text)
	}
}

func TestCalibratedTokensRequireMatchingProjection(t *testing.T) {
	h := phaseHistory()
	var old Window
	old.Observe(h[:3], nil, "first")
	old.RecordUsage(model.Usage{InputTokens: 100, CacheReadTokens: 600, OutputTokens: 10})
	next := old
	got := old.CalibratedTokens(next.Observe(h, nil, "first"))
	if got == nil || *got != 713 {
		t.Fatal("output was double-counted or input missed", got)
	}
	next = old
	if old.CalibratedTokens(next.Observe(h, nil, "other")) != nil {
		t.Fatal("reused count across models")
	}
	next = old
	h[1] = model.NewUserMessage("edit")
	if old.CalibratedTokens(next.Observe(h, nil, "first")) != nil {
		t.Fatal("reused count after edit")
	}
}

func TestNoAutomaticCompactionWithoutUsefulPrefix(t *testing.T) {
	m := &phaseModel{}
	c := Compactor{BudgetTokens: 16000}
	for _, force := range []bool{false, true} {
		step := core.PrepareStepFunctionOptions{Model: m, RecoverContext: force, Messages: []model.Message{model.NewSystemMessage("policy"), model.NewUserMessage("new request")}}
		_, got, err := Prepare(Config{Compact: &c}, nil)(t.Context(), step)
		if err != nil || got.History != nil || m.calls.Load() != 0 {
			t.Fatal("summarized policy or unsent request", err)
		}
	}
	h := phaseHistory()
	if out, err := c.Fit(t.Context(), m, "", h, nil); err != nil || out != nil || m.calls.Load() != 0 {
		t.Fatal("discarded retained history below the hard window", err)
	}
	if recentCut([]model.Message{model.NewSystemMessage("policy"), model.NewUserMessage("only task")}, 1) != 0 {
		t.Fatal("accepted a policy-only prefix")
	}
}

func TestResumedToolRoundCanRecoverWithoutPendingInput(t *testing.T) {
	m := &phaseModel{}
	step := core.PrepareStepFunctionOptions{Model: m, RecoverContext: true, Messages: []model.Message{
		model.NewUserMessage("task"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "a", ToolName: "read", Input: "{}"}}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: "a", Output: model.ToolResultOutputContentText{Text: "large"}}}},
	}}
	_, got, err := Prepare(Config{}, nil)(t.Context(), step)
	if err != nil || len(got.History) != 2 || got.History[1].Metadata.Kind != "handoff" || m.calls.Load() != 1 {
		t.Fatal("mistook completed tool round for pending input", err)
	}
}
