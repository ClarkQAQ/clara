package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"clara/pkg/core"
	"clara/pkg/model"
)

type checkpointModel struct {
	model.LanguageModel
	calls      atomic.Int32
	incomplete bool
}

func (m *checkpointModel) Provider() string { return "fixture" }
func (m *checkpointModel) Model() string    { return "fixture" }
func (m *checkpointModel) Stream(context.Context, model.Call) (model.StreamResponse, error) {
	m.calls.Add(1)
	return func(yield func(model.StreamPart) bool) {
		if m.incomplete {
			yield(model.StreamPart{Type: model.StreamPartTypeTextDelta, Delta: "partial"})
			return
		}
		yield(model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonStop})
	}, nil
}

type checkpointStore struct {
	core.Store
	rejectReset bool
}

func (s checkpointStore) Save(ctx context.Context, state core.State) error {
	if strings.Contains(string(state.ContextState), "reject") {
		return errors.New("checkpoint rejected")
	}
	if s.rejectReset && len(state.Events) > 0 && state.Events[len(state.Events)-1].Kind == "model.stream_reset" {
		return errors.New("stream reset checkpoint rejected")
	}
	return s.Store.Save(ctx, state)
}

func TestFailedStreamResetCheckpointKeepsPartial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		store := checkpointStore{Store: core.NewMemoryStore(), rejectReset: true}
		m := &checkpointModel{incomplete: true}
		session, err := core.NewSession(ctx, core.NewAgent(m, core.WithMaxRetries(1)), store)
		if err != nil {
			t.Fatal(err)
		}
		run, err := session.Start(ctx, core.AgentStreamCall{Prompt: "test reset", OnStreamReset: func() error { return nil }})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := run.Wait(ctx); err == nil || !strings.Contains(err.Error(), "stream reset checkpoint rejected") {
			t.Fatalf("expected reset checkpoint failure, got %v", err)
		}
		state, err := store.Load(ctx, session.ID())
		if err != nil {
			t.Fatal(err)
		}
		var parts []string
		for _, event := range state.Events {
			parts = append(parts, event.Kind)
		}
		if m.calls.Load() != 1 || strings.Join(parts, ",") != "run.started,text_delta,run.failed" {
			t.Fatalf("requests %d, events %v", m.calls.Load(), parts)
		}
	})
}

func TestContextCheckpointRestoresAndFailurePreventsDispatch(t *testing.T) {
	ctx := t.Context()
	store := checkpointStore{Store: core.NewMemoryStore()}
	m := &checkpointModel{}
	engine := core.NewAgent(m)
	session, err := core.NewSession(ctx, engine, store)
	if err != nil {
		t.Fatal(err)
	}
	first := json.RawMessage(`{"window":"first"}`)
	call := core.AgentStreamCall{Prompt: "first", PrepareStep: func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
		if len(step.ContextState) != 0 {
			t.Error("new session already had host state")
		}
		return ctx, core.PrepareStepResult{ContextState: first}, nil
	}}
	run, err := session.Start(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if err := session.Close(ctx); err != nil {
		t.Fatal(err)
	}
	restored, err := core.OpenSession(ctx, engine, store, session.ID())
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close(ctx)
	copy := restored.ContextState()
	copy[0] = 'x'
	if string(restored.ContextState()) != string(first) {
		t.Fatal("mutable state escaped session")
	}
	call.Prompt = "second"
	replacement := []core.Message{model.NewUserMessage("replacement")}
	call.PrepareStep = func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
		if string(step.ContextState) != string(first) {
			t.Error("window did not survive restore")
		}
		return ctx, core.PrepareStepResult{History: replacement, ContextState: json.RawMessage(`{"window":"reject"}`)}, nil
	}
	run, err = restored.Start(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(ctx); err == nil || !strings.Contains(err.Error(), "checkpoint rejected") {
		t.Fatal("failed checkpoint accepted", err)
	}
	if m.calls.Load() != 1 || string(restored.ContextState()) != string(first) {
		t.Fatal("failed checkpoint dispatched or replaced window")
	}
	state, err := store.Load(ctx, restored.ID())
	if err != nil || string(state.ContextState) != string(first) {
		t.Fatal("failed window persisted", err)
	}
	if len(state.Messages) < 2 || len(restored.Messages()) != len(state.Messages) {
		t.Fatal("failed replacement discarded the conversation")
	}
	nextWindow := json.RawMessage(`{"window":"compacted"}`)
	call.PrepareStep = func(ctx context.Context, _ core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
		return ctx, core.PrepareStepResult{History: replacement, ContextState: nextWindow}, nil
	}
	call.OnHistory = func([]core.Message) error {
		saved, err := store.Load(ctx, restored.ID())
		if err == nil && (len(saved.Messages) != 1 || string(saved.ContextState) != string(nextWindow)) {
			return errors.New("replacement history and window were checkpointed separately")
		}
		return err
	}
	run, err = restored.Start(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}

type rejectQueueStore struct{ core.Store }

func (s rejectQueueStore) Save(ctx context.Context, state core.State) error {
	if len(state.Queued) != 0 {
		return errors.New("queued input rejected")
	}
	return s.Store.Save(ctx, state)
}

func TestAcceptedInputSnapshotsSurviveInterruptionInDeliveryOrder(t *testing.T) {
	ctx := t.Context()
	store := core.NewMemoryStore()
	engine := core.NewAgent(&checkpointModel{})
	session, err := core.NewSession(ctx, engine, store)
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	call := core.AgentStreamCall{
		Messages: []model.Message{model.NewUserMessage("first"), model.NewUserMessage("second")},
		CaptureInput: func(_ context.Context, m model.Message) (json.RawMessage, error) {
			return json.Marshal(m.Content[0].(model.TextPart).Text)
		},
		PrepareStep: func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
			close(ready)
			<-ctx.Done()
			return ctx, core.PrepareStepResult{}, ctx.Err()
		},
	}
	run, err := session.Start(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	defer run.Cancel()
	<-ready
	if err := run.FollowUp(model.NewUserMessage("follow")); err != nil {
		t.Fatal(err)
	}
	steer := model.NewUserMessage("steer")
	steer.Metadata = &model.MessageMetadata{PlanMode: new(true)}
	if err := run.Steer(steer); err != nil {
		t.Fatal(err)
	}
	*steer.Metadata.PlanMode = false
	saved, err := store.Load(ctx, session.ID())
	if err != nil || len(saved.Queued) != 2 || len(saved.Inputs) != 1 || saved.Inputs[0].At != 0 || string(saved.Inputs[0].Data) != `"first"` {
		t.Fatalf("accepted inputs missing from checkpoint: %+v %v", saved.Inputs, err)
	}
	run.Cancel()
	_, _ = run.Wait(ctx)
	// Simulate a crash after recording a call but before recording its result.
	toolCall := model.ToolCallPart{ToolName: "read", ToolCallID: "call-1", Input: "{}"}
	saved.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{toolCall}}}
	saved.Pending = []core.Pending{{Call: toolCall}}
	saved.Revision = 1
	recovered := core.NewMemoryStore()
	if err := recovered.Save(ctx, saved); err != nil {
		t.Fatal(err)
	}
	restored, err := core.OpenSession(ctx, engine, recovered, session.ID())
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close(ctx)
	history, _, inputs := restored.PromptSnapshotWithInputs()
	if len(history) != 6 || history[3].Role != model.MessageRoleTool || history[4].Metadata.Kind != "steering" || history[5].Metadata.Kind != "followup" {
		t.Fatalf("recovery broke tool pairing or input order: %+v", history)
	}
	if mode := history[4].Metadata.PlanMode; mode == nil || !*mode {
		t.Fatal("queued mode was lost during recovery")
	}
	if len(inputs) != 3 || inputs[1].At != 4 || inputs[2].At != 5 || string(inputs[1].Data) != `"steer"` || string(inputs[2].Data) != `"follow"` {
		t.Fatalf("snapshots lost their input positions: %+v", inputs)
	}
	inputs[1].Data[0] = 'x'
	call.Messages = nil
	call.Prompt = "next"
	call.PrepareStep = func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
		if len(step.Inputs) != 4 || string(step.Inputs[1].Data) != `"steer"` || step.Inputs[3].At != 6 {
			return ctx, core.PrepareStepResult{}, errors.New("recovered input snapshots missing or mutable")
		}
		return ctx, core.PrepareStepResult{ContextState: json.RawMessage(`{"ready":true}`)}, nil
	}
	next, err := restored.Start(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := next.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	state, err := recovered.Load(ctx, session.ID())
	if err != nil || len(state.Queued) != 0 || len(state.Inputs) != 0 || len(state.ContextState) == 0 {
		t.Fatalf("applied snapshots were not consumed atomically: %+v, %v", state.Inputs, err)
	}
}

func TestRejectedQueueCheckpointDoesNotDeliverInput(t *testing.T) {
	ctx := t.Context()
	store := rejectQueueStore{core.NewMemoryStore()}
	session, err := core.NewSession(ctx, core.NewAgent(&checkpointModel{}), store)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close(ctx)
	ready, release := make(chan struct{}), make(chan struct{})
	run, err := session.Start(ctx, core.AgentStreamCall{Prompt: "first", PrepareStep: func(ctx context.Context, step core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
		close(ready)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return ctx, core.PrepareStepResult{}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	<-ready
	if err := run.Steer(model.NewUserMessage("rejected")); err == nil {
		t.Fatal("unsaved input accepted")
	}
	close(release)
	if _, err := run.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	for _, m := range session.Messages()[1:] {
		if m.Role == model.MessageRoleUser {
			t.Fatal("unsaved input entered the history")
		}
	}
}
