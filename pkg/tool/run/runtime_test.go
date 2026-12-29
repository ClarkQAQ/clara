package run

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/internal/tooltest"
	"clara/pkg/tool/subagent"
	"clara/pkg/tool/verification"
)

func TestIndependentReview(t *testing.T) {
	for _, test := range []struct {
		status, answer string
		invalid        bool
	}{
		{"passed", "proposed", false}, {"blocked", "missing access", false}, {"invalid", "", true},
	} {
		t.Run(test.status, func(t *testing.T) {
			manager := subagent.NewManager(func(ctx context.Context, spec subagent.Spec, child *subagent.Scope) (subagent.Setup, error) {
				if spec.Fork || spec.Role != "verifier" || !strings.Contains(spec.Message, "proposed") || !strings.Contains(spec.Message, "requested task") {
					t.Errorf("unexpected review %+v", spec)
				}
				submitted := false
				return subagent.Setup{Model: tooltest.ScriptModel{Respond: func(ctx context.Context, call model.Call) (model.StreamResponse, error) {
					if !submitted {
						submitted = true
						return tooltest.ToolCall("codemode", `return await tools.clara__verification__report({status:"`+test.status+`",evidence:"missing access"})`)
					}
					return tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return "No verdict.", nil }}.Stream(ctx, call)
				}}}, nil
			}, 1, 1)
			scope := manager.Scope(t.Context(), "", subagent.ScopeOptions{Event: func(_ context.Context, e subagent.Event) error {
				if strings.Contains(e.Text, "proposed") {
					t.Errorf("candidate leaked into %s activity", e.Kind)
				}
				return nil
			}})
			defer scope.Close(t.Context())
			r := Runtime{Mode: core.Persistent, State: &State{}, Tasks: scope}
			var output strings.Builder
			call := core.AgentStreamCall{Prompt: "requested task", OnTextDelta: func(_, text string) error { output.WriteString(text); return nil }}
			r.Bind(&call)
			engine := core.NewAgent(tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return "proposed", nil }})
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
	scope := subagent.NewManager(func(_ context.Context, spec subagent.Spec, child *subagent.Scope) (subagent.Setup, error) {
		return subagent.Setup{Model: tooltest.TextModel{Reply: func(ctx context.Context, _ model.Call) (string, error) {
			return "done", child.Send(ctx, "parent", spec.Message, false)
		}}}, nil
	}, 1, 1).Scope(t.Context(), "", subagent.ScopeOptions{})
	submit := func(name, text string) {
		t.Helper()
		if _, err := scope.Spawn(t.Context(), subagent.Spec{Name: name, Role: "general", Message: text}); err != nil {
			t.Fatal(err)
		}
		if _, err := scope.JoinReports(t.Context(), func() string { return "" }, false); err != nil {
			t.Fatal(err)
		}
	}
	defer scope.Close(t.Context())
	r := Runtime{Mode: core.Persistent, State: &State{}, Tasks: scope}
	history := []model.Message{model.NewUserMessage("Check the integration")}
	submit("api", "contract checked")
	original := r.PrepareStep(nil, history, nil, false)
	submit("ui", "client checked")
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
	ready := make(chan *subagent.Scope, 1)
	finish := make(chan struct{})
	manager := subagent.NewManager(func(_ context.Context, spec subagent.Spec, child *subagent.Scope) (subagent.Setup, error) {
		ready <- child
		return subagent.Setup{Model: tooltest.TextModel{Reply: func(ctx context.Context, _ model.Call) (string, error) {
			select {
			case <-finish:
				return "done", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}}}, nil
	}, 1, 1)
	scope := manager.Scope(ctx, "", subagent.ScopeOptions{})
	defer scope.Close(t.Context())
	info, err := scope.Spawn(ctx, subagent.Spec{Name: "backend", Role: "general", DisplayName: "Backend", Message: "Check the API"})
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
	if mail := scope.ReadMail(false); mail != "" {
		t.Fatalf("duplicate result: %s", mail)
	}
}

func TestVerificationCancellationAndClock(t *testing.T) {
	started := make(chan struct{})
	manager := subagent.NewManager(func(context.Context, subagent.Spec, *subagent.Scope) (subagent.Setup, error) {
		return subagent.Setup{Model: tooltest.TextModel{Reply: func(ctx context.Context, _ model.Call) (string, error) {
			close(started)
			<-ctx.Done()
			return "", ctx.Err()
		}}}, nil
	}, 1, 1)
	scope := manager.Scope(t.Context(), "", subagent.ScopeOptions{})
	defer scope.Close(t.Context())
	r := Runtime{Mode: core.Persistent, State: &State{WindowStart: time.Now().Add(-13 * time.Hour).UnixMilli()}, Tasks: scope}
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
		want    verification.Verdict
	}{
		{"plain JSON", nil, verification.Verdict{}},
		{"invalid and retry", []string{
			`return await tools.clara__verification__report({status:"waiting", evidence:"in progress", delay_ms:0})`,
			`return await tools.clara__verification__report({status:"waiting", evidence:"retry", delay_ms:250})`,
		}, verification.Verdict{Status: "waiting", Evidence: "retry", DelayMS: 250}},
		{"parallel", []string{`return await Promise.all([
			tools.clara__verification__report({status:"blocked",evidence:"first"}),
			tools.clara__verification__report({status:"passed",evidence:"second"})
		])`}, verification.Verdict{Status: "blocked", Evidence: "first"}},
		{"stop", []string{`await tools.clara__verification__report({status:"passed",evidence:"checked"}); throw Error("unreachable")`}, verification.Verdict{Status: "passed", Evidence: "checked"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, submissions := 0, 0
			scope := testScope(t, func(_ context.Context, _ subagent.Spec, child *subagent.Scope) (subagent.Setup, error) {
				authorize := func(_ context.Context, info model.ToolInfo, _ model.ToolCall) error {
					if info.Name != verification.Name {
						return errors.New("unexpected verification tool")
					}
					submissions++
					return nil
				}
				return subagent.Setup{Authorize: authorize, Model: tooltest.ScriptModel{Respond: func(ctx context.Context, call model.Call) (model.StreamResponse, error) {
					estimates := child.PromptDefinitions(child.PromptTools(nil))
					if len(estimates) != 1 || estimates[0].Name != "codemode" || len(call.Tools) != 1 || call.Tools[0].GetName() != "codemode" ||
						len(call.ScriptTools) != 1 || call.ScriptTools[0].GetName() != verification.Name {
						t.Error("verifier declarations, script grants and context estimate differ")
					}
					calls++
					if calls > len(tc.scripts) {
						return tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return plain, nil }}.Stream(ctx, call)
					}
					return tooltest.ToolCall("codemode", tc.scripts[calls-1])
				}}}, nil
			})
			r := Runtime{Mode: core.Persistent, State: &State{}, Tasks: scope}
			got, err := r.verify(t.Context(), "inspect")
			if got != tc.want || (err == nil) != (tc.want.Validate() == nil) || calls != max(1, len(tc.scripts)) || submissions != len(tc.scripts) {
				t.Fatalf("got %+v, err=%v, calls=%d, submissions=%d", got, err, calls, submissions)
			}
		})
	}
}

func TestVerificationRejectsDirectReport(t *testing.T) {
	var calls int
	scope := testScope(t, func(context.Context, subagent.Spec, *subagent.Scope) (subagent.Setup, error) {
		return subagent.Setup{Model: tooltest.ScriptModel{Respond: func(_ context.Context, call model.Call) (model.StreamResponse, error) {
			calls++
			switch calls {
			case 1:
				return tooltest.ToolCall(verification.Name, `{"status":"passed","evidence":"direct"}`)
			case 2:
				return tooltest.ToolCall("codemode", `return await tools.clara__verification__report({status:"blocked",evidence:"script"})`)
			default:
				return nil, errors.New("expected the scripted report to finish verification")
			}
		}}}, nil
	})
	r := Runtime{Mode: core.Persistent, State: &State{}, Tasks: scope}
	got, err := r.verify(t.Context(), "inspect")
	if err != nil || calls != 2 || got != (verification.Verdict{Status: "blocked", Evidence: "script"}) {
		t.Fatalf("got %+v, err=%v", got, err)
	}
}

func TestSubagentAsyncDefaultRuntime(t *testing.T) {
	finish := make(chan struct{})
	scope := testScope(t, func(_ context.Context, spec subagent.Spec, _ *subagent.Scope) (subagent.Setup, error) {
		return subagent.Setup{Model: tooltest.TextModel{Reply: func(ctx context.Context, _ model.Call) (string, error) {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-finish:
				return "task report", nil
			}
		}}}, nil
	})
	var step int
	parent := tooltest.ScriptModel{Respond: func(ctx context.Context, call model.Call) (model.StreamResponse, error) {
		step++
		switch step {
		case 1:
			return tooltest.ToolCall("codemode", `{"code":"await tools.clara__subagent__spawn({name:'async',task:'Report'})"}`)
		case 2:
			close(finish)
			return tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return "premature answer", nil }}.Stream(ctx, call)
		case 3:
			body, _ := json.Marshal(call.Prompt)
			if !strings.Contains(string(body), "task report") {
				t.Errorf("missing async report in %s", body)
			}
			return tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return "integrated", nil }}.Stream(ctx, call)
		}
		return nil, errors.New("unexpected request")
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var published strings.Builder
	call := core.AgentStreamCall{Prompt: "Delegate", OnTextDelta: func(_, text string) error { published.WriteString(text); return nil }}
	runtime := Runtime{Tasks: scope}
	runtime.Bind(&call)
	_, err := core.NewAgent(parent, core.WithTools(subagent.Tools(scope, true)...)).Stream(ctx, call)
	if err != nil || step != 3 || published.String() != "integrated" || scope.ReadMail(false) != "" {
		t.Fatalf("async report at step %d, published %q: %v", step, published.String(), err)
	}
}

func testScope(t *testing.T, factory subagent.Factory) *subagent.Scope {
	t.Helper()
	scope := subagent.NewManager(factory, 3, 2).Scope(t.Context(), "main", subagent.ScopeOptions{})
	t.Cleanup(func() { _ = scope.Close(context.Background()) })
	return scope
}
