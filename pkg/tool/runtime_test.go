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
				submitted := false
				return TaskSetup{Model: subagentModel{stream: func(ctx context.Context, call model.Call) (model.StreamResponse, error) {
					if !submitted {
						submitted = true
						return subagentToolCall("codemode", `return await tools.report_verification({status:"`+test.status+`",evidence:"missing access"})`)
					}
					return runtimeFixture{reply: func(context.Context, model.Call) (string, error) { return "No verdict.", nil }}.Stream(ctx, call)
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
	original := r.PrepareStep(nil, history, nil, false)
	scope.mail = []TaskInfo{{Name: "ui", Result: "client checked"}}
	retry := r.PrepareStep(nil, history, original, true)
	if len(retry) != 2 || retry[0].Kind != "agent_reports" || !strings.Contains(retry[0].Text, "contract checked") || retry[1].Source != "runtime clock" {
		t.Fatalf("context retry lost the original report or clock: %v", retry)
	}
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

func TestCodeModeVerificationRequiresSuccessfulReport(t *testing.T) {
	const plain = `{"status":"passed","evidence":"unsubmitted"}`
	for _, tc := range []struct {
		name    string
		scripts []string
		want    Verification
	}{
		{"plain JSON", nil, Verification{}},
		{"invalid and retry", []string{
			`return await tools.report_verification({status:"waiting", evidence:"in progress", delay_ms:0})`,
			`return await tools.report_verification({status:"waiting", evidence:"retry", delay_ms:250})`,
		}, Verification{Status: "waiting", Evidence: "retry", DelayMS: 250}},
		{"parallel", []string{`return await Promise.all([
			tools.report_verification({status:"blocked",evidence:"first"}),
			tools.report_verification({status:"passed",evidence:"second"})
		])`}, Verification{Status: "blocked", Evidence: "first"}},
		{"stop", []string{`await tools.report_verification({status:"passed",evidence:"checked"}); throw Error("unreachable")`}, Verification{Status: "passed", Evidence: "checked"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, submissions := 0, 0
			scope, _ := subagentFixture(t, func(_ context.Context, _ TaskSpec, child *TaskScope) (TaskSetup, error) {
				authorize := func(_ context.Context, info model.ToolInfo, _ model.ToolCall) error {
					if info.Name != verificationToolName {
						return errors.New("unexpected verification tool")
					}
					submissions++
					return nil
				}
				return TaskSetup{Authorize: authorize, Model: subagentModel{stream: func(ctx context.Context, call model.Call) (model.StreamResponse, error) {
					estimates := child.PromptDefinitions(child.PromptTools(nil))
					if len(estimates) != 1 || estimates[0].Name != "codemode" || len(call.Tools) != 1 || call.Tools[0].GetName() != "codemode" ||
						len(call.ScriptTools) != 1 || call.ScriptTools[0].GetName() != verificationToolName {
						t.Error("verifier declarations, script grants and context estimate differ")
					}
					calls++
					if calls > len(tc.scripts) {
						return runtimeFixture{reply: func(context.Context, model.Call) (string, error) { return plain, nil }}.Stream(ctx, call)
					}
					return subagentToolCall("codemode", tc.scripts[calls-1])
				}}}, nil
			}, nil)
			r := Runtime{Mode: core.Persistent, State: &RuntimeState{}, Tasks: scope}
			got, err := r.verify(t.Context(), "inspect")
			if got != tc.want || (err == nil) != (tc.want.validate() == nil) || calls != max(1, len(tc.scripts)) || submissions != len(tc.scripts) {
				t.Fatalf("got %+v, err=%v, calls=%d, submissions=%d", got, err, calls, submissions)
			}
		})
	}
}

func TestVerificationUsesOnlyCompletedScriptReceipts(t *testing.T) {
	const verdict = `{"status":"passed","evidence":"from receipt"}`
	script := core.ScriptMetadata{Complete: true, Resumed: true, Calls: []core.ScriptReceipt{
		{Name: verificationToolName, Stop: true, Rejected: true, Metadata: "rejected"},
		{Name: verificationToolName, Stop: true, Metadata: verdict},
	}}
	tool := model.ToolResultContent{ToolName: "codemode", StopTurn: true, Result: model.ToolResultOutputContentText{}}
	check := func(want string) {
		t.Helper()
		tool.ClientMetadata = model.WithResponseMetadata(Result{}, script).Metadata
		result := &core.AgentResult{
			Response: model.Response{Content: model.ResponseContent{model.TextContent{Text: "earlier progress"}}},
			Steps:    []core.StepResult{{Response: model.Response{Content: model.ResponseContent{tool}}}},
		}
		if got := verificationResult(result); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	check(verdict)
	script.Complete = false
	check("")
	script.Complete = true
	tool.StopTurn = false
	check("")
	tool.StopTurn = true
	tool.Result = model.ToolResultOutputContentError{Error: errors.New("interrupted")}
	check("")
}

func TestVerificationRejectsDirectReport(t *testing.T) {
	var calls int
	scope, _ := subagentFixture(t, func(context.Context, TaskSpec, *TaskScope) (TaskSetup, error) {
		return TaskSetup{Model: subagentModel{stream: func(_ context.Context, call model.Call) (model.StreamResponse, error) {
			calls++
			switch calls {
			case 1:
				return subagentToolCall(verificationToolName, `{"status":"passed","evidence":"direct"}`)
			case 2:
				return subagentToolCall("codemode", `return await tools.report_verification({status:"blocked",evidence:"script"})`)
			default:
				return nil, errors.New("expected the scripted report to finish verification")
			}
		}}}, nil
	}, nil)
	r := Runtime{Mode: core.Persistent, State: &RuntimeState{}, Tasks: scope}
	got, err := r.verify(t.Context(), "inspect")
	if err != nil || calls != 2 || got != (Verification{Status: "blocked", Evidence: "script"}) {
		t.Fatalf("got %+v, err=%v", got, err)
	}
}
