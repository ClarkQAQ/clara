package tool

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
)

func TestTaskTraceLiveStatus(t *testing.T) {
	var events []TaskEvent
	trace := newTaskTrace(t.Context(), func(_ context.Context, e TaskEvent) error {
		if _, visible := e.Summary(); visible {
			t.Errorf("task status leaked into parent activity: %v", e)
		}
		events = append(events, e)
		return nil
	}, TaskInfo{ID: "child"}, "/root")
	scope := TaskScope{trace: trace}
	if err := trace.prepare(core.PrepareStepFunctionOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := trace.prepare(core.PrepareStepFunctionOptions{RecoverContext: true}); err != nil {
		t.Fatal(err)
	}
	scope.ReportCompaction(true)
	scope.ReportCompaction(false)
	retries := 0
	call := core.AgentStreamCall{OnRetry: func(*core.ProviderError, time.Duration) { retries++ }}
	trace.observeRetries(&call, 3)
	call.OnRetry(nil, time.Second)
	for _, part := range []model.StreamPartType{model.StreamPartTypeError, model.StreamPartTypeTextStart, model.StreamPartTypeTextDelta} {
		if err := call.OnChunk(model.StreamPart{Type: part}); err != nil {
			t.Fatal(err)
		}
	}
	var kinds []string
	for _, e := range events {
		if e.Step != 1 {
			t.Fatalf("recovery started another child step: %d", e.Step)
		}
		kinds = append(kinds, e.Kind)
	}
	if retries != 1 || !slices.Equal(kinds, []string{"context.compact", "context.compact_end", "model.retry", "model.retry_end"}) {
		t.Fatalf("unexpected retries or status changes: %d %v", retries, kinds)
	}
	var retry map[string]int
	if json.Unmarshal([]byte(events[2].Text), &retry) != nil || retry["attempt"] != 1 || retry["limit"] != 3 || retry["delay_ms"] != 1000 {
		t.Fatalf("bad retry details: %s", events[2].Text)
	}
}

func TestTaskTraceQueuedRound(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ready, release := make(chan struct{}), make(chan struct{})
	manager := NewTaskManager(func(context.Context, TaskSpec, *TaskScope) (TaskSetup, error) {
		first := true
		return TaskSetup{Model: runtimeFixture{reply: func(ctx context.Context, _ model.Call) (string, error) {
			if first {
				first = false
				close(ready)
				select {
				case <-release:
					return "initial", nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
			return "followed", nil
		}}}, nil
	}, 1, 1)
	var mu sync.Mutex
	var rows []TaskEvent
	scope := manager.Scope(ctx, "", ScopeOptions{Event: func(_ context.Context, row TaskEvent) error {
		mu.Lock()
		rows = append(rows, row)
		mu.Unlock()
		return nil
	}})
	defer scope.Close(t.Context())
	info, err := scope.Spawn(ctx, TaskSpec{Role: "general", Name: "test", Message: "first"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := scope.Send(ctx, info.ID, "second", true); err != nil {
		t.Fatal(err)
	}
	close(release)
	if _, err := scope.Wait(ctx, info.ID, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	var kinds []string
	for _, e := range rows {
		if e.Kind == "delta" {
			continue
		}
		kinds = append(kinds, e.Kind)
		if e.Kind == "round" && (e.Round != 2 || e.Text != "second") || e.Kind == "followup" && !e.Queued || e.Kind == "completed" && e.Round != 2 {
			t.Fatalf("unexpected task event: %+v", e)
		}
	}
	if !slices.Equal(kinds, []string{"started", "followup", "answer", "round", "answer", "completed"}) {
		t.Fatalf("events %+v", rows)
	}
}

func TestTaskChangeVersions(t *testing.T) {
	var edits taskChanges
	ctx := context.WithValue(t.Context(), taskChangesKey{}, &edits)
	trackTaskEdit(ctx, taskEdit{to: "a", after: "created\n"})
	trackTaskEdit(ctx, taskEdit{from: "a", to: "b", before: "created\n", after: "updated\nend\n"})
	trackTaskEdit(ctx, taskEdit{from: "c", to: "c", before: "one\ntwo\n", after: "one\nthree\n"})
	trackTaskEdit(ctx, taskEdit{from: "c", to: "c", before: "other\n", after: "final\n"})
	trackTaskEdit(ctx, taskEdit{from: "d", to: "e", before: "d", after: "d"})
	trackTaskEdit(ctx, taskEdit{to: "removed", after: "x"})
	trackTaskEdit(ctx, taskEdit{from: "removed", before: "x"})
	changes := edits.take()
	if len(changes) != 4 || changes[0].Path != "b" || changes[0].Kind != "created" || changes[0].Added != 2 ||
		changes[1].Diff != "@@ -2,1 +2,1 @@\n-two\n+three\n" || !strings.Contains(changes[2].Diff, "-other") ||
		changes[3].OldPath != "d" || changes[3].Kind != "renamed" || changes[3].Diff != "" || len(edits.take()) != 0 {
		t.Fatalf("incorrect changes: %+v", changes)
	}
	trackTaskEdit(ctx, taskEdit{from: "e", before: "a\nb"})
	trackTaskEdit(ctx, taskEdit{to: "long", after: strings.Repeat("line\n", 30000)})
	got := edits.take()
	if len(got) != 2 || got[0].Removed != 2 || got[0].Kind != "deleted" || !got[1].Truncated || got[1].Added != 30000 {
		t.Fatal("expected deletion and bounded diff with full counts")
	}
}

func TestTaskTraceShellHistory(t *testing.T) {
	const legacy = `{"tool":"bash","kind":"result","bash_output":{"ref":"old","bytes":7,"exit_code":9}}`
	var event TaskEvent
	if err := json.Unmarshal([]byte(legacy), &event); err != nil || event.Tool != "bash" || event.ShellOutput == nil || event.ShellOutput.Ref != "old" {
		t.Fatalf("missing saved command: %+v, %v", event, err)
	}
	if detail := ShellOutputDetails(legacy); detail == nil || *detail != *event.ShellOutput {
		t.Fatalf("metadata differs: %+v", detail)
	}
	data, err := json.Marshal(event)
	if err != nil || strings.Contains(string(data), "bash_output") || !strings.Contains(string(data), "shell_output") {
		t.Fatalf("unexpected event metadata: %s, %v", data, err)
	}
}

func TestTaskTraceCommandEvents(t *testing.T) {
	var events []TaskEvent
	trace := newTaskTrace(t.Context(), func(_ context.Context, e TaskEvent) error {
		if _, ok := e.Summary(); ok {
			t.Errorf("unexpected parent entry for %s", e.Kind)
		}
		events = append(events, e)
		return nil
	}, TaskInfo{ID: "child", Name: "UI"}, "/root")
	call := core.AgentStreamCall{}
	scope := TaskScope{trace: trace}
	scope.observe(&call)
	if err := call.OnToolCall(core.ToolCallContent{ToolCallID: "child-call", ToolName: "shell", ScriptID: "script", ParentToolCallID: "code", Input: `{"command":"echo 1"}`}); err != nil {
		t.Fatal(err)
	}
	for i, text := range []string{"中", "文"} {
		if err := call.OnToolOutput("child-call", int64(i*3), text); err != nil {
			t.Fatal(err)
		}
	}
	result, _ := ShellResult(t.Context(), "中文", 0, false, nil)
	if err := call.OnToolResult(core.ToolResultContent{ToolCallID: "child-call", ToolName: "shell", ClientMetadata: result.Metadata, Result: model.ToolResultOutputContentText{Text: result.Content}}); err != nil {
		t.Fatal(err)
	}
	if len(events) != 4 || events[0].ToolScriptID != "script" || events[0].ParentCallID != "code" || events[1].Kind != "tool.output" || events[2].Offset != 3 || events[3].ShellOutput == nil || events[3].ShellOutput.Bytes != 6 {
		t.Fatalf("invalid trace %+v", events)
	}
}
