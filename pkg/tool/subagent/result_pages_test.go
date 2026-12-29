package subagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/internal/tooltest"
)

func TestTaskWaitContinuesExistingTaskAndPagesReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := tooltest.Store{}
		ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: store, OutputBytes: 65536, TaskWait: 10 * time.Minute})
		report := strings.Repeat("报告", 100000) + "尾"
		manager := NewManager(func(context.Context, Spec, *Scope) (Setup, error) {
			return Setup{Model: tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) {
				time.Sleep(11 * time.Minute)
				return report, nil
			}}}, nil
		}, 1, 1)
		scope := manager.Scope(ctx, "parent", ScopeOptions{})
		defer scope.Close(ctx)
		info, err := scope.Spawn(ctx, Spec{Name: "worker", Role: "general", Message: "Read"})
		if err != nil {
			t.Fatal(err)
		}
		timed, err := waitTask(ctx, scope, info.ID, 0)
		if err != nil || !strings.Contains(timed.Content, info.ID) || !strings.Contains(timed.Content, "clara__subagent__wait") {
			t.Fatalf("no continuation: %v %s", err, timed.Content)
		}
		done, err := scope.Wait(ctx, info.ID, 0)
		if err != nil || done.Status != "completed" || !strings.Contains(done.Result, "read") || store["0"] != report {
			t.Fatalf("completion %s, %d bytes, %v", done.Status, len(done.Result), err)
		}
	})
}

func TestTaskRegistryRetainsCompletedTasksBeyond256(t *testing.T) {
	manager := NewManager(func(context.Context, Spec, *Scope) (Setup, error) {
		return Setup{Model: tooltest.TextModel{Reply: func(context.Context, model.Call) (string, error) { return "done", nil }}}, nil
	}, 1, 1)
	ctx := t.Context()
	scope := manager.Scope(ctx, "parent", ScopeOptions{})
	defer scope.Close(ctx)
	for i := range 257 {
		info, err := scope.Spawn(ctx, Spec{Name: fmt.Sprintf("child_%d", i), Role: "general", Message: "Inspect"})
		if err != nil {
			t.Fatal(err)
		}
		done, err := scope.Wait(ctx, info.ID, time.Minute)
		if err != nil || done.Status != "completed" {
			t.Fatalf("task %d: %v", i, err)
		}
	}
	list, err := scope.List(ctx)
	if err != nil || len(list) != 257 {
		t.Fatalf("kept %d tasks: %v", len(list), err)
	}
}

func TestHalfMiBHandoffPreservesTaskMessagesAndEvents(t *testing.T) {
	text := strings.Repeat("交", (512<<10)/3) + "ok"
	ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Store: tooltest.Store{}, OutputBytes: 512 << 10})
	manager := NewManager(func(_ context.Context, spec Spec, child *Scope) (Setup, error) {
		if spec.Message != text {
			return Setup{}, errors.New("incomplete brief")
		}
		return Setup{Model: tooltest.TextModel{Reply: func(ctx context.Context, _ model.Call) (string, error) {
			if err := child.Send(ctx, "parent", text, false); err != nil {
				return "", err
			}
			return text, nil
		}}}, nil
	}, 1, 1)
	events := make(chan Event, 12)
	scope := manager.Scope(ctx, "parent", ScopeOptions{Event: func(_ context.Context, e Event) error {
		events <- e
		return nil
	}})
	defer scope.Close(ctx)
	input, _ := json.Marshal(subagentSpawn{Name: "handoff", Role: "researcher", Task: text})
	created, err := spawnTool(scope).Run(ctx, model.ToolCall{Input: string(input)})
	if err != nil || created.IsError {
		t.Fatalf("spawn: %.120s %v", created.Content, err)
	}
	done, err := scope.Wait(ctx, "handoff", time.Minute)
	if err != nil || done.Status != "completed" || done.Result != text {
		t.Fatalf("completed %s, %d bytes: %v", done.Status, len(done.Result), err)
	}
	message, err := scope.Wait(ctx, "", time.Second)
	if err != nil || message.Result != text {
		t.Fatalf("parent received %d bytes: %v", len(message.Result), err)
	}
	close(events)
	seen := map[string]bool{}
	for e := range events {
		switch e.Kind {
		case "started", "reply", "completed":
			if e.Text != text || e.Truncated {
				t.Fatalf("%s event kept %d of %d bytes", e.Kind, len(e.Text), len(text))
			}
			seen[e.Kind] = true
		}
	}
	if len(seen) != 3 {
		t.Fatalf("missing events, saw %v", seen)
	}
}
