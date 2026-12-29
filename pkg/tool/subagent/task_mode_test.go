package subagent

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"testing"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/plan"
)

type taskModeModel struct {
	model.LanguageModel
	start   <-chan struct{}
	actions []string
	modes   []bool
}

func (m *taskModeModel) Stream(ctx context.Context, _ model.Call) (model.StreamResponse, error) {
	if m.start != nil {
		select {
		case <-m.start:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	i := len(m.modes)
	m.modes = append(m.modes, plan.InMode(ctx))
	if i < len(m.actions) && m.actions[i] != "" {
		name, args := m.actions[i], "{}"
		if name == "codemode" {
			args = `return await tools.clara__subagent__spawn({name:"nested",role:"general",task:"Inspect.",context:"fork",wait:true})`
		}
		return slices.Values([]model.StreamPart{
			{Type: model.StreamPartTypeToolCall, ID: strconv.Itoa(i), ToolCallName: name, ToolCallInput: args},
			{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
		}), nil
	}
	return slices.Values([]model.StreamPart{{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonStop}}), nil
}

func TestTaskModeFollowsDeliveredInputAndNestedDelegation(t *testing.T) {
	started, start := make(chan struct{}), make(chan struct{})
	child := &taskModeModel{start: start, actions: []string{
		"write", "write", "codemode", "", // Execution, then steering into Plan Mode.
		"write", "", // Queued execution follow-up, delivered only when idle.
		"write", "", "write", "", // Two more turns after completion.
	}}
	nested := &taskModeModel{actions: []string{"write", ""}}
	var prepared, writes, sampled []bool
	write := tool.Func(tool.Definition{Name: "write", Effects: []tool.Effect{tool.EffectWrite}}, func(ctx context.Context, _ struct{}) (tool.Result, error) {
		writes = append(writes, plan.InMode(ctx))
		return tool.TextResult("Done."), nil
	})
	manager := NewManager(func(ctx context.Context, spec Spec, scope *Scope) (Setup, error) {
		if spec.Name == "nested" {
			if !plan.InMode(ctx) {
				t.Error("nested factory missed Plan Mode")
			}
			return Setup{Model: nested, Tools: []tool.Tool{write}}, nil
		}
		return Setup{Model: child, Tools: []tool.Tool{write, spawnTool(scope)},
			CaptureInput: func(ctx context.Context, _ model.Message) (json.RawMessage, error) {
				sampled = append(sampled, plan.InMode(ctx))
				return nil, nil
			},
			PrepareStep: func(ctx context.Context, _ core.PrepareStepFunctionOptions) (context.Context, core.PrepareStepResult, error) {
				if len(prepared) == 0 {
					close(started)
				}
				prepared = append(prepared, plan.InMode(ctx))
				return ctx, core.PrepareStepResult{}, nil
			}}, nil
	}, 2, 2)
	ctx := t.Context()
	scope := manager.Scope(ctx, "parent", ScopeOptions{AllowedTools: []string{"write", "clara__subagent__spawn"},
		History: func() []model.Message {
			past := model.NewUserMessage("Old instructions.")
			past.Metadata = &model.MessageMetadata{Kind: "steering", PlanMode: new(true)}
			return []model.Message{past}
		}})
	defer scope.Close(ctx)
	task, err := scope.Spawn(ctx, Spec{Name: "child", Role: "general", Message: "Begin.", Fork: true})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("child task did not start")
	}
	if err := scope.Send(plan.WithMode(ctx, true), task.ID, "Inspect.", false); err != nil {
		t.Fatal(err)
	}
	if err := scope.Send(ctx, task.ID, "Execute when idle.", true); err != nil {
		t.Fatal(err)
	}
	close(start)
	wait := func() {
		t.Helper()
		if info, err := scope.Wait(ctx, task.ID, 5*time.Second); err != nil || info.Status != "completed" {
			t.Fatalf("wait: %+v, %v", info, err)
		}
	}
	wait()
	for _, planning := range []bool{true, false} {
		if err := scope.Send(plan.WithMode(ctx, planning), task.ID, "Another turn.", true); err != nil {
			t.Fatal(err)
		}
		wait()
	}
	want := []bool{false, true, true, true, false, false, true, true, false, false}
	if !slices.Equal(prepared, want) || !slices.Equal(child.modes, want) || !slices.Equal(nested.modes, []bool{true, true}) {
		t.Fatalf("prepare %v, model %v, nested %v", prepared, child.modes, nested.modes)
	}
	if !slices.Equal(sampled, []bool{false, true, false, true, false}) {
		t.Fatalf("input mode snapshots: %v", sampled)
	}
	if !slices.Equal(writes, []bool{false, false, false}) {
		t.Fatalf("unexpected writes: %v", writes)
	}
}
