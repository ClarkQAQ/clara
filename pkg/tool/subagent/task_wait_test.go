package subagent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/internal/tooltest"
)

func runTaskWait(t *testing.T, scope *Scope, timeout time.Duration, options string) string {
	t.Helper()
	wait := WaitAgent(scope)
	checked := tool.WithRun(wait, func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) != timeout {
			t.Errorf("wait deadline = %v, want %v", time.Until(deadline), timeout)
		}
		return wait.Run(ctx, call)
	})
	parent := tooltest.ScriptModel{Respond: func(context.Context, model.Call) (model.StreamResponse, error) {
		return tooltest.ToolCall("codemode", `return await tools.clara.subagent.wait({target:"worker"`+options+`})`)
	}}
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Timeout: timeout})
	agent := core.NewAgent(parent, core.WithTools(checked), core.WithStopConditions(core.StepCountIs(1)))
	var content string
	_, err := agent.Stream(ctx, core.AgentStreamCall{Prompt: "Wait.", OnToolResult: func(result core.ToolResultContent) error {
		text, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Result)
		if !ok {
			t.Errorf("unexpected wait result: %+v", result.Result)
		}
		content = text.Text
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func TestTaskWaitInheritsToolTimeoutAndResumes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		firstWait time.Duration
		options   string
	}{
		{"uninterrupted", 0, ""},
		{"one minute requested", 20 * time.Minute, ", timeout_ms: 60000"},
		{"one minute configured", time.Minute, ", timeout_ms: 1800000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Timeout: 20 * time.Minute})
				var calls atomic.Int32
				manager := NewManager(func(context.Context, Spec, *Scope) (Setup, error) {
					return Setup{Model: tooltest.TextModel{Reply: func(ctx context.Context, _ model.Call) (string, error) {
						calls.Add(1)
						select {
						case <-time.After(15 * time.Minute):
							return "completed exactly once", nil
						case <-ctx.Done():
							return "", ctx.Err()
						}
					}}}, nil
				}, 1, 1)
				scope := manager.Scope(ctx, "parent", ScopeOptions{})
				defer scope.Close(ctx)
				start := time.Now()
				info, err := scope.Spawn(ctx, Spec{Name: "worker", Role: "general", Message: "Inspect."})
				if err != nil {
					t.Fatal(err)
				}
				if tc.firstWait > 0 {
					pending := runTaskWait(t, scope, tc.firstWait, tc.options)
					if time.Since(start) != time.Minute || !strings.Contains(pending, "clara__subagent__wait") || !strings.Contains(pending, "worker") {
						t.Fatalf("short wait at %v: %s", time.Since(start), pending)
					}
					list, err := scope.List(ctx)
					if err != nil || len(list) != 1 || list[0].ID != info.ID || list[0].Status != "running" {
						t.Fatalf("task after timeout: %+v, %v", list, err)
					}
				}
				raw := runTaskWait(t, scope, 20*time.Minute, "")
				var done Info
				if json.Unmarshal([]byte(raw), &done) != nil || done.Status != "completed" || done.ID != info.ID || done.Result != "completed exactly once" || time.Since(start) != 15*time.Minute || calls.Load() != 1 {
					t.Fatalf("resumed at %v, calls %d: %s", time.Since(start), calls.Load(), raw)
				}
				again, err := scope.Wait(ctx, info.ID, 0)
				if err != nil || again.ID != done.ID || again.Result != done.Result || scope.takeMail() != "" || calls.Load() != 1 {
					t.Fatalf("duplicate or missing result: %+v, %v", again, err)
				}
			})
		})
	}
}

func TestCancelWaitAndInterruptTask(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Timeout: 20 * time.Minute})
		stopped := make(chan struct{})
		manager := NewManager(func(context.Context, Spec, *Scope) (Setup, error) {
			return Setup{Model: tooltest.TextModel{Reply: func(ctx context.Context, _ model.Call) (string, error) {
				<-ctx.Done()
				close(stopped)
				return "", ctx.Err()
			}}}, nil
		}, 1, 1)
		scope := manager.Scope(ctx, "parent", ScopeOptions{})
		defer scope.Close(ctx)
		info, err := scope.Spawn(ctx, Spec{Name: "worker", Role: "general", Message: "Inspect."})
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		wait, cancel := context.WithCancel(ctx)
		defer cancel()
		time.AfterFunc(time.Minute, cancel)
		out, err := WaitAgent(scope).Run(wait, model.ToolCall{Input: `{"target":"worker"}`})
		if !errors.Is(err, context.Canceled) || out.Content != "" || time.Since(start) != time.Minute {
			t.Fatalf("cancelled wait: %s, %v", out.Content, err)
		}
		select {
		case <-stopped:
			t.Fatal("canceling the wait stopped the child")
		default:
		}
		if err := scope.Interrupt(ctx, info.ID); err != nil {
			t.Fatal(err)
		}
		done, err := scope.Wait(ctx, info.ID, 0)
		if err != nil || done.Status != "cancelled" || time.Since(start) != time.Minute {
			t.Fatalf("interrupt: %+v, %v", done, err)
		}
		<-stopped
	})
}
