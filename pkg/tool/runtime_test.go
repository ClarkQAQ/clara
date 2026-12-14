package tool

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
)

type runtimeFixture struct {
	model.LanguageModel
	reply func(context.Context, model.Call) (string, error)
}

func (m runtimeFixture) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	text, err := m.reply(ctx, call)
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

func TestIndependentReview(t *testing.T) {
	for _, test := range []struct {
		status, answer string
		invalid        bool
	}{
		{"passed", "proposed", false}, {"blocked", "missing access", false}, {"invalid", "", true},
	} {
		t.Run(test.status, func(t *testing.T) {
			manager := NewTaskManager(func(ctx context.Context, spec TaskSpec, child *TaskScope) (TaskSetup, error) {
				if spec.Fork || spec.Role != "verifier" || !strings.Contains(spec.Message, "proposed") || !strings.Contains(spec.Message, "requested task") {
					t.Errorf("unexpected review %+v", spec)
				}
				return TaskSetup{Model: runtimeFixture{reply: func(ctx context.Context, call model.Call) (string, error) {
					if len(call.Tools) != 1 || call.Tools[0].GetName() != "report_verification" {
						t.Error("verifier tool missing")
					}
					return `{"status":"` + test.status + `","evidence":"missing access"}`, nil
				}}}, nil
			}, 1, 1)
			scope := manager.Scope(t.Context(), "", ScopeOptions{Event: func(_ context.Context, e TaskEvent) error {
				if strings.Contains(e.Text, "proposed") {
					t.Errorf("candidate leaked into %s activity", e.Kind)
				}
				return nil
			}})
			defer scope.Close(t.Context())
			r := Runtime{Mode: core.Persistent, State: &RuntimeState{}, Tasks: scope}
			var output strings.Builder
			call := core.AgentStreamCall{Prompt: "requested task", OnTextDelta: func(_, text string) error { output.WriteString(text); return nil }}
			r.Bind(&call)
			engine := core.NewAgent(runtimeFixture{reply: func(context.Context, model.Call) (string, error) { return "proposed", nil }})
			result, err := engine.Stream(t.Context(), call)
			if test.invalid != (err != nil) || output.String() != test.answer {
				t.Fatalf("published %q, err %v", output.String(), err)
			}
			if err == nil && result.Response.Content.Text() != test.answer {
				t.Fatal("history differs from published text")
			}
			if items, _ := scope.List(t.Context()); len(items) != 0 {
				t.Fatalf("leaked verifier: %+v", items)
			}
		})
	}
}

func TestPersistentReviewKeepsReportsFromStepsAndJoin(t *testing.T) {
	scope := NewTaskManager(nil, 1, 1).Scope(t.Context(), "", ScopeOptions{})
	defer scope.Close(t.Context())
	r := Runtime{Mode: core.Persistent, State: &RuntimeState{}, Tasks: scope}
	history := []model.Message{model.NewUserMessage("Check the integration")}
	scope.mail = []TaskInfo{{Name: "api", Result: "contract checked"}}
	r.Step(nil, history)
	scope.mail = []TaskInfo{{Name: "ui", Result: "client checked"}}
	decision, err := r.review(t.Context(), history, "candidate")
	if err != nil || !strings.Contains(decision.Feedback, "client checked") || strings.Contains(decision.Feedback, "contract checked") {
		t.Fatalf("unexpected reports at join: %+v, %v", decision, err)
	}
	for range 40 {
		history = append(history, model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
			model.ToolCallPart{ToolName: "read", Input: strings.Repeat("x", 1024)},
		}})
	}
	brief := r.reviewBrief(history, "", "integrated")
	if strings.Count(brief, "contract checked") != 1 || strings.Count(brief, "client checked") != 1 {
		t.Fatal("long tool history displaced or duplicated worker reports")
	}
}

func TestTaskMailboxAndFollowup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ready := make(chan *TaskScope, 1)
	finish := make(chan struct{})
	manager := NewTaskManager(func(_ context.Context, spec TaskSpec, child *TaskScope) (TaskSetup, error) {
		ready <- child
		return TaskSetup{Model: runtimeFixture{reply: func(ctx context.Context, _ model.Call) (string, error) {
			select {
			case <-finish:
				return "done", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}}}, nil
	}, 1, 1)
	scope := manager.Scope(ctx, "", ScopeOptions{})
	defer scope.Close(t.Context())
	info, err := scope.Spawn(ctx, TaskSpec{Name: "backend", Role: "general", DisplayName: "Backend", Message: "Check the API"})
	if err != nil || info.Path != "/root/backend" {
		t.Fatalf("spawn %+v: %v", info, err)
	}
	child := <-ready
	if err := child.Send(ctx, "parent", "contract", false); err != nil {
		t.Fatal(err)
	}
	first, err := scope.Wait(ctx, "", time.Second)
	if err != nil || first.ID != info.ID || first.Status != "message" || first.Result != "contract" {
		t.Fatalf("mail %+v: %v", first, err)
	}
	close(finish)
	done, err := scope.Wait(ctx, "", time.Second)
	if err != nil || done.Status != "completed" || done.Result != "done" {
		t.Fatalf("result %+v: %v", done, err)
	}
	if err := scope.Send(ctx, info.Path, "Follow up", true); err != nil {
		t.Fatal(err)
	}
	if _, err := scope.Wait(ctx, info.ID, time.Second); err != nil {
		t.Fatal(err)
	}
	if mail := scope.takeMail(); mail != "" {
		t.Fatalf("duplicate result: %s", mail)
	}
}

func TestVerificationCancellationAndClock(t *testing.T) {
	started := make(chan struct{})
	manager := NewTaskManager(func(context.Context, TaskSpec, *TaskScope) (TaskSetup, error) {
		return TaskSetup{Model: runtimeFixture{reply: func(ctx context.Context, _ model.Call) (string, error) {
			close(started)
			<-ctx.Done()
			return "", ctx.Err()
		}}}, nil
	}, 1, 1)
	scope := manager.Scope(t.Context(), "", ScopeOptions{})
	defer scope.Close(t.Context())
	r := Runtime{Mode: core.Persistent, State: &RuntimeState{WindowStart: time.Now().Add(-13 * time.Hour).UnixMilli()}, Tasks: scope}
	if got := r.WithClock(nil); len(got) != 1 || time.Since(time.UnixMilli(r.State.WindowStart)) > time.Minute {
		t.Fatal("window did not refresh")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := r.review(ctx, []model.Message{model.NewUserMessage("test")}, "pending"); done <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("verification did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("verifier did not stop")
	}
}
