package terminal

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tui"
)

func TestToolGroupUpdatesInPlaceAndCommitsOnce(t *testing.T) {
	a := testApp(t)
	started := time.Now()
	first := session.NewToolActivity(model.ToolCallContent{ToolCallID: "first", ToolName: "exec_command", Input: `{"command":"printf first"}`}, started)
	second := session.NewToolActivity(model.ToolCallContent{ToolCallID: "second", ToolName: "read", Input: `{"path":"file.go"}`}, started)
	a.onToolActivity(first)
	a.onToolActivity(second)
	if len(a.view.history) != 0 || len(a.toolGroup) != 2 {
		t.Fatal("running tools entered scrollback")
	}
	second.Status = "succeeded"
	second.Output = "file contents"
	a.onToolActivity(second)
	if len(a.view.history) != 0 {
		t.Fatal("parallel group committed before all results")
	}
	exit := 3
	first.Status = "failed"
	first.ExitCode = &exit
	first.Output = "command output"
	a.onToolActivity(first)
	if len(a.toolGroup) != 0 || len(a.view.history) != 2 {
		t.Fatalf("tool group %+v history %+v", a.toolGroup, a.view.history)
	}
	rows := strings.Join(a.view.cellRows(a.view.history[0]), "\n")
	if !strings.Contains(tui.StripStyles(rows), "Shell(printf first) · exit 3") || !strings.Contains(rows, "└ command output") {
		t.Fatalf("tool layout %q", rows)
	}
	// A later update of a retained command changes that cell instead of adding a result message.
	first.Output += "\nmore output"
	a.onToolActivity(first)
	if len(a.view.history) != 2 || !a.reflow {
		t.Fatal("tool update duplicated its source cell")
	}
	for _, width := range []int{100, 32, 12, 2} {
		a.view.Width = width
		for _, row := range a.view.toolRows(first, time.Now()) {
			if tui.Width(tui.StripStyles(row)) > width {
				t.Fatalf("tool row exceeds width %d: %q", width, row)
			}
		}
	}
}

func TestToolInputRestoresActivityAfterReply(t *testing.T) {
	for _, tc := range []struct {
		name, event string
		end, plan   bool
	}{
		{"closed text", "tool_input_start", true, false},
		{"open text", "tool_input_start", false, false},
		{"buffered plan", "tool_input_delta", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			a.run, a.runPlanning = &core.Run{ID: "run"}, tc.plan
			screen := newScreen(a.view.Width, a.view.Height)
			a.view.Output = screen
			emit := func(kind string, data any) {
				body, _ := json.Marshal(data)
				a.onRunEvent(runEvent{event: core.Event{Kind: kind, Data: body}})
			}
			draw := func() string {
				t.Helper()
				if err := a.draw(); err != nil {
					t.Fatal(err)
				}
				return strings.Join(screen.lines(), "\n")
			}
			emit("model.started", nil)
			emit("text_delta", model.StreamPart{ID: "text", Delta: "Preparing the script."})
			if tc.end {
				emit("text_end", model.StreamPart{ID: "text"})
			}
			emit(tc.event, model.StreamPart{ID: "call", ToolCallName: "shell", Delta: "partial arguments"})
			live := draw()
			if strings.Count(live, "Preparing the script.") != 1 || strings.Contains(live, "partial arguments") ||
				!strings.Contains(screen.lines()[screen.y-3], a.activity.header+" (esc to interrupt)") {
				t.Fatalf("missing activity during tool generation:\n%s", live)
			}
			tool := session.NewToolActivity(model.ToolCallContent{ToolCallID: "call", ToolName: "shell", Input: `{"command":"pwd"}`}, time.Now())
			emit("tool.activity", tool)
			live = draw()
			if strings.Count(live, "Preparing the script.") != 1 || strings.Count(live, "(esc to interrupt)") != 1 ||
				!strings.Contains(live, "Shell(pwd)") || strings.Contains(live, a.activity.header) {
				t.Fatalf("tool did not replace generation activity:\n%s", live)
			}
		})
	}
}

func TestActivityDuringBufferedModelOutput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := testApp(t)
		a.run = &core.Run{ID: "run"}
		a.activity.start()
		reply := runEvent{event: core.Event{Kind: "text_delta", Data: []byte(`{"delta":"more"}`)}}
		a.onRunEvent(reply)
		time.Sleep(time.Second - time.Millisecond)
		if strings.Contains(strings.Join(a.pane().Rows, "\n"), "to interrupt") {
			t.Fatal("activity displaced a streaming reply")
		}
		time.Sleep(time.Millisecond)
		row := a.pane().Rows[0]
		time.Sleep(100 * time.Millisecond)
		if !strings.Contains(row, a.activity.header+" (esc to interrupt)") || row == a.pane().Rows[0] {
			t.Fatalf("missing animation while waiting for output: %q", row)
		}
		a.onRunEvent(reply)
		if strings.Contains(strings.Join(a.pane().Rows, "\n"), "to interrupt") {
			t.Fatal("activity stayed visible when text resumed")
		}
	})
}

func TestLiveToolSharesInterruptHint(t *testing.T) {
	a := testApp(t)
	a.run = &core.Run{ID: "run"}
	a.view.Color = true
	a.host.Config.TUI.Keymap = map[string]map[string]string{"composer": {"cancel": "ctrl-x"}}
	start := time.Now().Add(-time.Second)
	first := session.NewToolActivity(model.ToolCallContent{ToolCallID: "read", ToolName: "read", Input: `{"path":"file.go"}`}, start)
	last := session.NewToolActivity(model.ToolCallContent{ToolCallID: "shell", ToolName: "shell", Input: `{"command":"sleep 15 && echo waited"}`}, start)
	last.Output = "live output"
	a.onToolActivity(first)
	a.onToolActivity(last)
	screen := func() string { return tui.StripStyles(strings.Join(a.pane().Rows, "\n")) }
	for _, expanded := range []bool{false, true} {
		a.view.outputsExpanded = expanded
		live := screen()
		if strings.Count(live, "to interrupt)") != 1 || !strings.Contains(live, "s (ctrl+x to interrupt)\n  └ live output") || strings.Contains(live, "Running ") {
			t.Fatalf("expanded=%v, unexpected parallel activity:\n%s", expanded, live)
		}
	}
	a.view.outputsExpanded = false
	a.host.Config.TUI.ShowTooltips = new(false)
	if live := screen(); strings.Contains(live, "to interrupt") || strings.Contains(live, "Running ") {
		t.Fatalf("hidden tooltip left an extra activity:\n%s", live)
	}
	a.host.Config.TUI.ShowTooltips = nil
	last.Status = "succeeded"
	a.onToolActivity(last)
	if live := screen(); strings.Count(live, "to interrupt)") != 1 || !strings.Contains(strings.Split(live, "\n")[0], "(ctrl+x to interrupt)") {
		t.Fatalf("hint did not move to the remaining call:\n%s", live)
	}
	first.Status = "succeeded"
	a.onToolActivity(first)
	if history := tui.StripStyles(a.view.Buffer.String()); strings.Contains(history, "to interrupt") || !strings.Contains(history, "Shell(") {
		t.Fatalf("unexpected committed activity:\n%s", history)
	}
}

func TestLiveToolHintWithinWidth(t *testing.T) {
	now := time.Unix(70, 0)
	for _, name := range []string{"shell", "codemode"} {
		command := strings.Repeat("echo 检查 && ", 25)
		group := []session.ToolActivity{{Name: name, Status: "running", CallID: name, Started: now.Add(-time.Second), Detail: command, Arguments: command}}
		for _, width := range []int{1, 4, 16, 26, 48, 80} {
			p := painter{Screen: tui.Screen{Width: width, Color: true}}
			rows, active := p.toolGroupRows(group, now, " (esc to interrupt)")
			live := tui.StripStyles(strings.Join(rows, "\n"))
			if !active || width >= 48 && strings.Count(live, "1.0s (esc to interrupt)") != 1 {
				t.Fatalf("%s, width %d: %q", name, width, live)
			}
			for _, row := range rows {
				if tui.Width(tui.StripStyles(row)) > width {
					t.Fatalf("%s, width %d: overflowed %q", name, width, row)
				}
			}
		}
	}
}

func TestStandardToolActivityLabels(t *testing.T) {
	a := testApp(t)
	a.run = &core.Run{ID: "run"}
	now := time.Now()
	for _, test := range []struct {
		tool, input, title, detail string
	}{
		{"read", `{"ref":"output-23"}`, "Read", "output-23"},
		{"clara__context__list", `{"query":"rotation"}`, "ContextList", "rotation"},
		{"clara__context__compress", `{}`, "ContextCompress", ""},
		{"clara__context__fold", `{}`, "ContextFold", ""},
		{"clara__session__list", `{"query":"draft"}`, "SessionList", "draft"},
		{"clara__model__list", `{}`, "ModelList", ""},
		{"clara__web__search", `{"query":"go"}`, "WebSearch", "go"},
		{"clara__web__fetch", `{"url":"https://go.dev"}`, "WebFetch", "https://go.dev"},
		{"clara__library__stat", `{"path":"src/main.go"}`, "LibraryStat", "src/main.go"},
		{"clara__plan__get", `{}`, "PlanGet", ""},
		{"clara__plan__update", `{"plan":[{"step":"Write code","status":"pending"}]}`, "PlanUpdate", ""},
		{"clara__subagent__spawn", `{"name":"repo_survey","task":"Inspect the repo"}`, "SubagentSpawn", "repo_survey"},
		{"clara__subagent__list", `{}`, "SubagentList", ""},
		{"clara__subagent__send", `{"to":"task_1","message":"Inspect the repo"}`, "SubagentSend", "task_1"},
		{"clara__subagent__answer", `{"name":"task_1"}`, "SubagentAnswer", "task_1"},
		{"clara__subagent__config", `{"name":"task_1"}`, "SubagentConfig", "task_1"},
		{"clara__subagent__configure", `{"name":"task_1","reasoning":"high"}`, "SubagentConfigure", "task_1"},
		{"clara__subagent__wait", `{"target":"task_1","timeout_ms":1000}`, "SubagentWait", "task_1"},
		{"clara__subagent__stop", `{"name":"task_1"}`, "SubagentStop", "task_1"},
		{"clara__subagent__close", `{"target":"task_1"}`, "SubagentClose", "task_1"},
		{"clara__subagent__list", `{"role":"external","cursor":"page-2"}`, "SubagentList", "external"},
		{"clara__library__stat", `{}`, "LibraryStat", ""},
		{"clara__subagent__wait", `{"target":42}`, "SubagentWait", ""},
		{"clara__subagent__spawn", `{"name":"repo_survey"`, "SubagentSpawn", ""},
	} {
		t.Run(test.tool, func(t *testing.T) {
			activity := session.NewToolActivity(model.ToolCallContent{ToolName: test.tool, Input: test.input}, now)
			a.toolGroup = []session.ToolActivity{activity}
			summary := tui.StripStyles(strings.Join(a.pane().Rows, "\n"))
			if !strings.Contains(summary, test.title+"(") || strings.Contains(summary, "Running "+test.title) || strings.Count(summary, "(esc to interrupt)") != 1 {
				t.Fatalf("running tool summary %q", summary)
			}
			activity.Status = "succeeded"
			rows := a.view.cellRows(session.Cell{Kind: "tool", Tool: &activity})
			_, heading, _ := strings.Cut(tui.StripStyles(rows[0]), " ")
			want := test.title + "(" + test.detail + ")"
			if heading != want {
				t.Fatalf("tool heading %q, want %q", heading, want)
			}
		})
	}
}

func TestActivityHintRetryAndPublicSummary(t *testing.T) {
	a := testApp(t)
	a.run = &core.Run{ID: "run"}
	now := time.Now()
	a.activity.start()
	a.activity.header = "Proofing"
	rows := strings.Join(a.activityRows(now), "\n")
	if !strings.Contains(tui.StripStyles(rows), "Proofing (esc to interrupt)") {
		t.Fatalf("activity row %q", rows)
	}
	retry := session.RetryStatus{Attempt: 2, Limit: 3, DelayMS: 3000, Kind: "server", Message: "HTTP 503"}
	body, _ := json.Marshal(retry)
	a.onRunEvent(runEvent{event: core.Event{Kind: "model.retry", Data: body}})
	rows = strings.Join(a.activityRows(a.activity.retryUntil.Add(-2500*time.Millisecond)), "\n")
	if !strings.Contains(rows, "Reconnecting… 2/3") || !strings.Contains(rows, "HTTP 503 · retry in 3s") {
		t.Fatalf("retry activity %q", rows)
	}
	summary := model.StreamPart{ID: "reasoning", ProviderMetadata: model.ProviderMetadata{ReasoningSummary: []string{"**Inspecting the workspace**\nCheck the project layout."}}}
	body, _ = json.Marshal(summary)
	a.onRunEvent(runEvent{event: core.Event{Kind: "reasoning_delta", Data: body}})
	rows = strings.Join(a.pane().Rows, "\n")
	if a.activity.retry != nil || strings.Count(rows, "Check the project layout.") != 1 || strings.Contains(rows, "Inspecting the workspace") {
		t.Fatalf("summary did not restore activity: %q", rows)
	}
	a.onRunEvent(runEvent{event: core.Event{Kind: "reasoning_end", Data: body}})
	a.onRunEvent(runEvent{event: core.Event{Kind: "reasoning_end", Data: body}})
	if rows = strings.Join(a.pane().Rows, "\n"); strings.Contains(rows, "Check the project layout.") {
		t.Fatalf("summary remained after the stream ended: %q", rows)
	}
	if elapsedCompact(2*time.Hour+3*time.Minute+4*time.Second) != "2h 03m 04s" {
		t.Fatal("elapsed time format differs")
	}
	a.host.Config.TUI.ShowTooltips = new(false)
	a.activity.header = "Proofing"
	if got := tui.StripStyles(a.activityRows(now.Add(65 * time.Second))[0]); !strings.HasSuffix(got, " Proofing") {
		t.Fatalf("activity with hints disabled: %q", got)
	}
	a.run = nil
	if a.activityRows(now) != nil {
		t.Fatal("completed activity row remained visible")
	}
}

func TestRetryClearsOnResponseAndFinalFailurePreservesDraft(t *testing.T) {
	for _, draft := range []string{"", "My next instruction"} {
		t.Run(draft, func(t *testing.T) {
			a := testApp(t)
			a.run = &core.Run{ID: "failed"}
			a.stopRun = func() {}
			a.submittedPromptCells = []session.Cell{promptCell("Retry this prompt", nil)}
			a.editor.replace(draft)
			a.activity.start()
			a.activity.retry = &session.RetryStatus{Attempt: 1, Limit: 3}
			a.onRunEvent(runEvent{event: core.Event{Kind: "model.responding"}})
			if a.activity.retry != nil {
				t.Fatal("reconnect message remained after a response")
			}
			a.onRunEvent(runEvent{event: core.Event{Kind: "run.failed"}, done: true, err: errTest("request failed")})
			want := draft
			if want == "" {
				want = "Retry this prompt"
			}
			if a.editor.text != want || a.activityRows(time.Now()) != nil || a.run != nil {
				t.Fatalf("failure left stale state or discarded draft: %q %+v", a.editor.text, a.activity)
			}
		})
	}
}

func TestModelMessageBoundariesAndInterruptedText(t *testing.T) {
	a := testApp(t)
	send := func(kind string, part model.StreamPart) {
		body, _ := json.Marshal(part)
		a.onRunEvent(runEvent{event: core.Event{Kind: kind, Data: body}})
	}
	for _, text := range []string{"I will inspect the project.", "I found the failing command."} {
		send("text_start", model.StreamPart{ID: text})
		send("text_delta", model.StreamPart{ID: text, Delta: text})
		send("text_end", model.StreamPart{ID: text})
	}
	if len(a.view.history) != 2 || a.view.history[0].Text == a.view.history[1].Text {
		t.Fatalf("progress messages merged: %+v", a.view.history)
	}
	send("text_delta", model.StreamPart{ID: "partial", Delta: "Received before the stream disconnected."})
	a.flushStream()
	failure := session.Failure{Kind: "stream", Message: "Connection interrupted"}
	a.activity.failure = &failure
	a.runError(errTest("unexpected EOF"))
	if len(a.view.history) != 4 || a.view.history[2].Text != "Received before the stream disconnected." || !strings.Contains(a.view.history[3].Text, "stream") {
		t.Fatalf("interrupted text or error lost: %+v", a.view.history)
	}
}

func TestStreamResetRebuildsOnlyTheCurrentAttempt(t *testing.T) {
	for _, mode := range []prompt.Mode{prompt.Execute, prompt.Plan} {
		t.Run(string(mode), func(t *testing.T) {
			a := testApp(t)
			a.mode = mode
			a.run = &core.Run{ID: "run"}
			var screen bytes.Buffer
			a.view.Output = &screen
			emit := func(kind string, data any) {
				body, err := json.Marshal(data)
				if err != nil {
					t.Fatal(err)
				}
				a.onRunEvent(runEvent{event: core.Event{Kind: kind, Data: body}})
			}
			a.view.message("assistant", "Completed step.")
			emit("model.started", nil)
			emit("text_delta", model.StreamPart{ID: "first", Delta: "<proposed_plan>\nObsolete plan.\n</proposed_plan>"})
			a.flushStream()
			a.view.message("notice", "Background work completed.")
			emit("text_delta", model.StreamPart{ID: "last", Delta: strings.Repeat("Obsolete row.\n", 20)})
			emit("reasoning_delta", model.StreamPart{ProviderMetadata: model.ProviderMetadata{ReasoningSummary: []string{"Old title"}}})
			emit("model.retry", session.RetryStatus{Attempt: 1, Limit: 3})
			if err := a.draw(); err != nil {
				t.Fatal(err)
			}
			if len(a.committedRows) == 0 || !strings.Contains(screen.String(), "Obsolete row.") || !strings.Contains(screen.String(), "Reconnecting") {
				t.Fatalf("partial output and retry were not displayed: %q", screen.String())
			}
			screen.Reset()
			emit("model.stream_reset", nil)
			if err := a.draw(); err != nil {
				t.Fatal(err)
			}
			if a.stream != "" || a.streamID != "" || a.sawText || len(a.committedRows) != 0 || !a.activity.lastText.IsZero() || a.activity.header == "Old title" {
				t.Fatalf("old attempt state remained: %q %+v", a.stream, a.activity)
			}
			if len(a.view.history) != 2 || !strings.Contains(screen.String(), "Completed step.") ||
				!strings.Contains(screen.String(), "Background work completed.") || strings.Contains(screen.String(), "Obsolete") {
				t.Fatalf("scrollback after reset: %q", screen.String())
			}
			emit("model.responding", nil)
			emit("text_delta", model.StreamPart{ID: "first", Delta: "Replacement answer."})
			emit("text_end", model.StreamPart{ID: "first"})
			emit("step.completed", model.Response{Content: model.ResponseContent{model.TextContent{Text: "Replacement answer."}}})
			if len(a.view.history) != 3 || a.view.history[2].Kind != "assistant" || a.view.history[2].Text != "Replacement answer." {
				t.Fatalf("replacement response: %+v", a.view.history)
			}
		})
	}
}

func TestStreamResetAfterTranscriptGap(t *testing.T) {
	a := testApp(t)
	a.onRunEvent(runEvent{snapshot: &session.Turn{Prompt: "Prompt", Cells: []session.Cell{
		{Kind: "assistant", Text: "Completed step."}, {Kind: "assistant", Text: "Superseded block."},
		{Kind: "user", Text: "Steering."},
	}, StreamedCells: []int{1}, Partial: "Superseded partial."}})
	a.onRunEvent(runEvent{event: core.Event{Kind: "model.stream_reset"}})
	if len(a.view.history) != 3 || a.view.history[1].Text != "Completed step." || a.view.history[2].Text != "Steering." || a.stream != "" {
		t.Fatalf("reset after gap damaged restored transcript: %+v, partial %q", a.view.history, a.stream)
	}
}

type errTest string

func (e errTest) Error() string { return string(e) }
