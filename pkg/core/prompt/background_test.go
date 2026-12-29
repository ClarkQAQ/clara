package prompt

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
)

func (*phaseModel) Stream(context.Context, model.Call) (model.StreamResponse, error) {
	return slices.Values([]model.StreamPart{
		{Type: model.StreamPartTypeContent, Content: model.TextContent{Text: "new answer"}},
		{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonStop},
	}), nil
}

func TestSessionBackgroundFinishesAfterReply(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c := phaseCompactor()
	c.PendingFrom, c.Scope = nil, SummaryScope{}
	c.ActiveContextTokens = new(int64(702))
	m := &phaseModel{block: make(chan struct{}), started: make(chan struct{})}
	var worker *BackgroundSummary
	prepare := Prepare(Config{Compact: &c}, nil)
	engine := core.NewAgent(m, core.WithPrepareStep(func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
		worker = SessionBackground(step, nil)
		return prepare(ctx, step)
	}))
	store := core.NewMemoryStore()
	s, err := core.NewSession(ctx, engine, store)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(ctx)
	run, err := s.Start(ctx, core.AgentStreamCall{Messages: phaseHistory()[:4], Prompt: "pending"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	w, err := LoadWindow(s.ContextState())
	if err != nil || worker == nil || w.Summary == nil || w.Summary.Text != "" {
		t.Fatal("missing pending checkpoint", err)
	}
	before := s.Messages()
	close(m.block)
	select {
	case <-worker.Done():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	w, err = LoadWindow(s.ContextState())
	if err != nil || w.Summary == nil || w.Summary.Text != "earlier work" || !reflect.DeepEqual(before, s.Messages()) {
		t.Fatal("late summary changed history or was lost", err)
	}
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	reopened, err := core.OpenSession(ctx, engine, store, s.ID())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(ctx)
	run, err = reopened.Start(ctx, core.AgentStreamCall{Prompt: "after reopening"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = run.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	h := reopened.Messages()
	if len(h) != len(before)+1 || !handoffMessage(h[0]) || !reflect.DeepEqual(h[1:len(h)-2], before[2:]) || m.calls.Load() != 1 {
		t.Fatalf("lost suffix or failed to reuse the checkpoint: calls=%d, messages=%d", m.calls.Load(), len(h))
	}
}

func TestInterruptedBackgroundResumesOnlyForMatchingHistory(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c := phaseCompactor()
	c.ActiveContextTokens = new(int64(701))
	h := phaseHistory()
	_, w, err := (Window{}).Prepare(h, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := &phaseModel{started: make(chan struct{}), block: make(chan struct{})}
	c.Background = ConversationBackground("chat", nil)
	if _, err := c.Fit(ctx, m, "", h, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := c.Checkpoint(w)
	if err != nil {
		t.Fatal(err)
	}
	p := c.Background.current.Load()
	c.Background.Close()
	select {
	case <-p.finished:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	w, err = LoadWindow(raw)
	if err != nil || w.Summary == nil || w.Summary.Text != "" || p.err == nil {
		t.Fatal("interrupted summary not recoverable", err)
	}
	c.ActiveContextTokens = new(int64(200))
	for _, tc := range []struct{ stale, disabled, start bool }{{true, false, false}, {false, true, false}, {false, false, true}} {
		c.Background = ConversationBackground("chat", nil)
		c.Policy.BackgroundTokens = 200
		if tc.disabled {
			c.Policy.BackgroundTokens = 0
		}
		c.RestoreSummary(w)
		h := phaseHistory()
		if tc.stale {
			h[0] = model.NewUserMessage("revised")
		}
		out, err := c.Fit(ctx, m, "", h, nil)
		if err != nil || out != nil || (c.Background.Done() != nil) != tc.start {
			t.Fatal("incorrect restart", tc, err)
		}
		c.Background.Close()
	}
}

func TestMissingUsagePreservesLastMeasurement(t *testing.T) {
	h := phaseHistory()
	var w Window
	w.Observe(h[:1], nil, "route")
	w.RecordUsage(model.Usage{TotalTokens: 100})
	w.Observe(h[:3], nil, "route")
	w.RecordUsage(model.Usage{})
	next := w
	report := next.Observe(h, nil, "route")
	got := w.CalibratedTokens(report)
	if got == nil || *got != 100+tokensForBytes(len("preserve this task"))+tokensForBytes(len("ok"))+tokensForBytes(len("next input")) {
		t.Fatal("unmetered response lost", got)
	}
	next.RecordUsage(model.Usage{TotalTokens: 204})
	if next.Projection.Estimated || next.Projection.ReportedTokens != 204 {
		t.Fatal("failed to resume metering")
	}
	h[0] = model.NewUserMessage(strings.Repeat("x", 22))
	next.Observe(h, nil, "route")
	if next.Projection.ReportedTokens != 0 {
		t.Fatal("estimate survived a prefix edit")
	}
}

func TestLateForegroundCheckpointCannotEraseReadySummary(t *testing.T) {
	for _, onUsage := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		m := &phaseModel{block: make(chan struct{}), started: make(chan struct{})}
		c := phaseCompactor()
		c.ActiveContextTokens = new(int64(701))
		prepare := Prepare(Config{Compact: &c}, nil)
		s, err := core.NewSession(ctx, core.NewAgent(m), nil)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		run, err := s.Start(ctx, core.AgentStreamCall{Messages: phaseHistory()[:4], Prompt: "now",
			PrepareStep: func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
				ctx, result, err := prepare(ctx, step)
				if err != nil {
					return ctx, result, err
				}
				done := SessionBackground(step, nil).Done()
				// Hold an encoded but uncommitted pending marker across completion.
				commit := func() (json.RawMessage, error) {
					close(m.block)
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-done:
						return result.ContextState, nil
					}
				}
				result.RecordUsage = nil
				if onUsage {
					result.RecordUsage = func(model.Usage) (json.RawMessage, error) { return commit() }
				} else {
					result.ContextState, err = commit()
				}
				return ctx, result, err
			},
		})
		if err == nil {
			_, err = run.Wait(ctx)
		}
		w, loadErr := LoadWindow(s.ContextState())
		closeErr := s.Close(ctx)
		cancel()
		if err != nil || loadErr != nil || closeErr != nil || w.Summary == nil || w.Summary.Text != "earlier work" {
			t.Fatalf("onUsage=%v late checkpoint lost summary: %v %v %v", onUsage, err, loadErr, closeErr)
		}
	}
}
