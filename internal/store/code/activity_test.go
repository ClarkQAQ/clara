package code

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
)

func TestToolSnapshotReplacesCallAndSurvivesSerialization(t *testing.T) {
	tool := NewToolActivity(model.ToolCallContent{ToolCallID: "call", ToolName: "exec_command", Input: `{"command":"printf hello"}`}, time.Now())
	state := Turn{ID: "run"}
	emit := func(sequence uint64, activity ToolActivity) {
		body, _ := json.Marshal(activity)
		state.collect([]core.Event{{Sequence: sequence, RunID: "run", Kind: "tool.activity", Data: body}})
	}
	emit(1, tool)
	exit := 7
	metadata, _ := json.Marshal(map[string]any{"clara_command": CommandOutcome{Output: "hello\nfailed command", ExitCode: &exit, DurationMS: 240}})
	result := model.ToolResultContent{ToolCallID: "call", ToolName: "exec_command", Result: model.ToolResultOutputContentError{Error: errFixture("exit failed")}, ClientMetadata: string(metadata)}
	tool = tool.WithResult(result, time.Now())
	emit(2, tool)
	if len(state.Cells) != 1 || state.Cells[0].Tool == nil {
		t.Fatalf("tool split into multiple cells: %+v", state.Cells)
	}
	got := state.Cells[0].Tool
	if got.Status != "failed" || got.ExitCode == nil || *got.ExitCode != 7 || got.Output != "hello\nfailed command" {
		t.Fatalf("tool %+v", got)
	}
	body, _ := json.Marshal(state)
	var restored Turn
	if err := json.Unmarshal(body, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Cells[0].Tool.ExitCode == nil || *restored.Cells[0].Tool.ExitCode != 7 {
		t.Fatal("structured tool data lost")
	}
	var legacy Turn
	if err := json.Unmarshal([]byte(`{"Cells":[{"Kind":"activity","Text":"exec_command old"}]}`), &legacy); err != nil || legacy.Cells[0].Text != "exec_command old" {
		t.Fatal("old text records no longer readable")
	}
}

type errFixture string

func (e errFixture) Error() string { return string(e) }

func TestCommandPreviewKeepsUTF8TailAcrossOverlappingFrames(t *testing.T) {
	var activity ToolActivity
	var body strings.Builder
	for _, chunk := range []string{strings.Repeat("界🙂", commandPreviewBytes) + "tail", "more", "末", strings.Repeat("x", commandPreviewBytes), "后"} {
		body.WriteString(chunk)
		offset := activity.OutputBytes
		activity.AppendOutput(offset, chunk)
		activity.AppendOutput(offset, chunk)
		if activity.OutputBytes != int64(body.Len()) || activity.Output != CommandPreview(body.String()) {
			t.Fatalf("offset=%d, output bytes=%d, preview=%d", offset, activity.OutputBytes, len(activity.Output))
		}
	}
}

func TestToolPreviewKeepsHeadAndTailAndEmptyPollKeepsOutput(t *testing.T) {
	text := "first\n" + strings.Repeat("middle line\n", 4000) + "last"
	preview, omitted := PreviewOutput(text, 1000)
	if !strings.HasPrefix(preview, "first") || !strings.HasSuffix(preview, "last") || omitted == 0 {
		t.Fatalf("preview omitted=%d %.100s", omitted, preview)
	}
	tool := ToolActivity{CallID: "background", Name: "exec_command", Status: "background", Started: time.Now(), SessionID: "exec_test", Output: "earlier output"}
	body, _ := json.Marshal(map[string]any{"clara_command": CommandOutcome{Running: true, SessionID: "exec_test"}})
	tool = tool.WithResult(model.ToolResultContent{ClientMetadata: string(body)}, time.Now())
	if tool.Output != "earlier output" || tool.Status != "background" {
		t.Fatalf("empty poll lost previous output: %+v", tool)
	}
}

func TestTextBoundariesDoNotDuplicateAtCheckpoint(t *testing.T) {
	turn := Turn{ID: "run"}
	data := func(value any) json.RawMessage { body, _ := json.Marshal(value); return body }
	turn.collect([]core.Event{
		{Sequence: 1, RunID: "run", Kind: "text_delta", Data: data(model.StreamPart{Delta: "First progress."})},
		{Sequence: 2, RunID: "run", Kind: "text_end", Data: data(model.StreamPart{})},
		{Sequence: 3, RunID: "run", Kind: "text_delta", Data: data(model.StreamPart{Delta: "Second progress."})},
		{Sequence: 4, RunID: "run", Kind: "text_end", Data: data(model.StreamPart{})},
	})
	if len(turn.Cells) != 2 || turn.StreamedText != "First progress.Second progress." {
		t.Fatalf("message boundaries %+v", turn)
	}
}

func TestStreamResetReplacesOnlySupersededText(t *testing.T) {
	turn := Turn{ID: "run"}
	emit := func(kind, data string) {
		turn.collect([]core.Event{{Sequence: turn.Cursor + 1, RunID: turn.ID, Kind: kind, Data: json.RawMessage(data)}})
	}
	emit("text_delta", `{"Delta":"Completed step."}`)
	emit("text_end", "")
	emit("step.completed", "")
	emit("text_delta", `{"Delta":"Closed text block."}`)
	emit("text_end", "")
	emit("input.steering", `"Keep this instruction."`)
	emit("text_delta", `{"Delta":"Unfinished block."}`)
	emit("model.retry", "")
	if turn.Partial != "Unfinished block." || len(turn.Cells) != 3 {
		t.Fatalf("backoff discarded output: %+v", turn)
	}
	emit("model.stream_reset", "")
	if turn.Partial != "" || turn.StreamedText != "" || len(turn.StreamedCells) != 0 || len(turn.Cells) != 2 ||
		turn.Cells[0].Text != "Completed step." || turn.Cells[1].Kind != "user" || turn.Bytes != len("Completed step.Keep this instruction.") {
		t.Fatalf("reset failed to isolate the interrupted attempt: %+v", turn)
	}
	emit("text_delta", `{"Delta":"Final partial."}`)
	emit("model.error", `{"Kind":"stream","Message":"unexpected EOF"}`)
	emit("run.failed", `{"Error":"unexpected EOF"}`)
	if len(turn.Cells) != 4 || turn.Cells[2].Kind != "assistant" || turn.Cells[2].Text != "Final partial." || turn.Cells[3].Kind != "error" {
		t.Fatalf("missing final attempt or failure: %+v", turn)
	}
}

func TestEditActivityShowsCurrentAndHistoricalPaths(t *testing.T) {
	for input, want := range map[string]string{`{"path":"main.go","edits":[{"oldText":"old","newText":"new"}]}`: "main.go", `{"input":"[/legacy.go#1234]\n..."}`: "[/legacy.go#1234]"} {
		got := NewToolActivity(model.ToolCallContent{ToolName: "edit", Input: input}, time.Now())
		if got.Title != "Edit" || got.Detail != want {
			t.Fatalf("edit activity: %+v", got)
		}
	}
}

func TestPublicThoughtCountAndStreamReset(t *testing.T) {
	turn := Turn{ID: "run"}
	at := time.Now()
	emit := func(kind string, summary ...string) {
		data, err := json.Marshal(model.StreamPart{Delta: "raw delta", ProviderMetadata: model.ProviderMetadata{ReasoningSummary: summary}})
		if err != nil {
			t.Fatal(err)
		}
		turn.collect([]core.Event{{Sequence: turn.Cursor + 1, RunID: turn.ID, At: at, Kind: kind, Data: data}})
	}
	emit("reasoning_end")
	emit("reasoning_end", "First summary")
	emit("reasoning_end", "Second summary")
	if len(turn.Cells) != 1 || turn.Cells[0].Text != "First summary" || turn.Cells[0].Kind != ThoughtKind || !turn.Cells[0].ThoughtAt.Equal(at) {
		t.Fatalf("invalid thought step: %+v", turn.Cells)
	}
	emit("model.stream_reset")
	if len(turn.Cells) != 0 || turn.Bytes != 0 {
		t.Fatal("failed attempt left a thought step")
	}
	emit("reasoning_end", "Replacement")
	emit("step.completed")
	emit("reasoning_end", "Follow-up")
	if len(turn.Cells) != 2 || turn.Cells[0].Text != "Replacement" || turn.Cells[1].Text != "Follow-up" {
		t.Fatal("thought steps merged across responses")
	}
}
