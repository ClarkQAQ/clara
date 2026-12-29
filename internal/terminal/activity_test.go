package terminal

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"

	session "clara/internal/store/code"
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
	if !strings.Contains(stripStyles(rows), "Shell(printf first) · exit 3") || !strings.Contains(rows, "└ command output") {
		t.Fatalf("tool layout %q", rows)
	}
	// A later update of a retained command changes that cell instead of adding a result message.
	first.Output += "\nmore output"
	a.onToolActivity(first)
	if len(a.view.history) != 2 || !a.reflow {
		t.Fatal("tool update duplicated its source cell")
	}
	for _, width := range []int{100, 32, 12, 2} {
		a.view.width = width
		for _, row := range a.view.toolRows(first, time.Now()) {
			if widthOf(stripStyles(row)) > width {
				t.Fatalf("tool row exceeds width %d: %q", width, row)
			}
		}
	}
}

func TestLiveToolSharesInterruptHint(t *testing.T) {
	a := testApp(t)
	a.run = &core.Run{ID: "run"}
	a.view.color = true
	a.host.Config.TUI.Keymap = map[string]map[string]string{"composer": {"cancel": "ctrl-x"}}
	start := time.Now().Add(-time.Second)
	first := session.NewToolActivity(model.ToolCallContent{ToolCallID: "read", ToolName: "read", Input: `{"path":"file.go"}`}, start)
	last := session.NewToolActivity(model.ToolCallContent{ToolCallID: "shell", ToolName: "shell", Input: `{"command":"sleep 15 && echo waited"}`}, start)
	last.Output = "live output"
	a.onToolActivity(first)
	a.onToolActivity(last)
	screen := func() string { return stripStyles(strings.Join(a.pane().rows, "\n")) }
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
	if history := stripStyles(a.view.buf.String()); strings.Contains(history, "to interrupt") || !strings.Contains(history, "Shell(") {
		t.Fatalf("unexpected committed activity:\n%s", history)
	}
}

func TestLiveToolHintWithinWidth(t *testing.T) {
	now := time.Unix(70, 0)
	for _, name := range []string{"shell", "codemode"} {
		command := strings.Repeat("echo 检查 && ", 25)
		group := []session.ToolActivity{{Name: name, Status: "running", CallID: name, Started: now.Add(-time.Second), Detail: command, Arguments: command}}
		for _, width := range []int{1, 4, 16, 26, 48, 80} {
			p := painter{width: width, color: true}
			rows, active := p.toolGroupRows(group, now, " (esc to interrupt)")
			live := stripStyles(strings.Join(rows, "\n"))
			if !active || width >= 48 && strings.Count(live, "1.0s (esc to interrupt)") != 1 {
				t.Fatalf("%s, width %d: %q", name, width, live)
			}
			for _, row := range rows {
				if widthOf(stripStyles(row)) > width {
					t.Fatalf("%s, width %d: overflowed %q", name, width, row)
				}
			}
		}
	}
}

func TestSkillToolActivity(t *testing.T) {
	a := testApp(t)
	a.run = &core.Run{ID: "run"}
	now := time.Now()
	activity := session.NewToolActivity(model.ToolCallContent{
		ToolCallID: "skill",
		ToolName:   "read_skill",
		Input:      `{"name":"git-commit"}`,
	}, now)
	a.onToolActivity(activity)
	rows := stripStyles(strings.Join(a.view.toolRows(a.toolGroup[0], now), "\n"))
	if !strings.Contains(rows, "Skill(git-commit)") {
		t.Fatalf("running tool rows %q", rows)
	}
	summary := stripStyles(strings.Join(a.pane().rows, "\n"))
	if !strings.Contains(summary, "Skill(git-commit)") || strings.Contains(summary, "Running Skill") || strings.Count(summary, "(esc to interrupt)") != 1 {
		t.Fatalf("running tool summary %q", summary)
	}
	activity.Status = "succeeded"
	activity.Output = "Skill instructions"
	a.onToolActivity(activity)
	rows = stripStyles(strings.Join(a.view.cellRows(a.view.history[0]), "\n"))
	if !strings.Contains(rows, "Skill(git-commit)") || !strings.Contains(rows, "└ Skill instructions") {
		t.Fatalf("completed tool rows %q", rows)
	}

	var restored session.Cell
	if err := json.Unmarshal([]byte(`{
		"Kind":"tool",
		"Tool":{
			"name":"read_skill_resource",
			"title":"read_skill_resource",
			"detail":"git-commit references/style.md",
			"arguments":"{\"name\":\"git-commit\",\"path\":\"references/style.md\"}",
			"status":"failed",
			"error":"resource missing"
		}
	}`), &restored); err != nil {
		t.Fatal(err)
	}
	rows = stripStyles(strings.Join(a.view.cellRows(restored), "\n"))
	if !strings.Contains(rows, "Skill(git-commit/references/style.md) · failed") || !strings.Contains(rows, "└ resource missing") {
		t.Fatalf("restored tool rows %q", rows)
	}
}

func TestSkillToolActivityArgumentFallbacks(t *testing.T) {
	a := testApp(t)
	now := time.Now()
	for _, test := range []struct {
		name, tool, input, want string
	}{
		{"missing name", "read_skill", `{}`, "Skill"},
		{"missing resource name", "read_skill_resource", `{"path":"style.md"}`, "Skill"},
		{"missing resource path", "read_skill_resource", `{"name":"git-commit"}`, "Skill(git-commit)"},
		{"no arguments", "read_skill", "", "Skill"},
		{"malformed arguments", "read_skill_resource", `{"name":"git-commit"`, "Skill"},
		{"invalid argument type", "read_skill_resource", `{"name":"git-commit","path":2}`, "Skill"},
	} {
		t.Run(test.name, func(t *testing.T) {
			activity := session.NewToolActivity(model.ToolCallContent{ToolName: test.tool, Input: test.input}, now)
			_, heading, _ := strings.Cut(stripStyles(a.view.toolRows(activity, now)[0]), " ")
			if heading != test.want {
				t.Fatalf("tool heading %q, want %q", heading, test.want)
			}
		})
	}
}

func TestStandardToolActivityLabels(t *testing.T) {
	a := testApp(t)
	a.run = &core.Run{ID: "run"}
	now := time.Now()
	for _, test := range []struct {
		tool, input, title, detail string
	}{
		{"stat", `{"path":"src/main.go"}`, "Stat", "src/main.go"},
		{"fs_instructions", `{"path":"src"}`, "Instructions", "src"},
		{"review_changes", `{"kind":"staged","offset":20}`, "ReviewChanges", "staged"},
		{"get_plan", `{}`, "Plan", ""},
		{"update_plan", `{"plan":[{"step":"Write code","status":"pending"}]}`, "UpdatePlan", ""},
		{"get_goal", `{}`, "Goal", ""},
		{"update_goal", `{"status":"completed","summary":"Verified the changes"}`, "UpdateGoal", "completed"},
		{"spawn_agent", `{"task_name":"repo_survey","message":"Inspect the repo"}`, "SpawnAgent", "repo_survey"},
		{"subagent_task", `{"task_name":"repo_survey"}`, "SubagentTask", "repo_survey"},
		{"list_agents", `{}`, "ListAgents", ""},
		{"send_message", `{"target":"task_1","message":"Inspect the repo"}`, "SendMessage", "task_1"},
		{"followup_task", `{"target":"task_1"}`, "FollowupTask", "task_1"},
		{"wait_agent", `{"target":"task_1","timeout_ms":1000}`, "WaitAgent", "task_1"},
		{"interrupt_agent", `{"target":"task_1"}`, "InterruptAgent", "task_1"},
		{"close_agent", `{"target":"task_1"}`, "CloseAgent", "task_1"},
		{"list_acp_sessions", `{"role":"external","cursor":"page-2"}`, "ListACPSessions", "external"},
		{"stat", `{}`, "Stat", ""},
		{"wait_agent", `{"target":42}`, "WaitAgent", ""},
		{"spawn_agent", `{"task_name":"repo_survey"`, "SpawnAgent", ""},
	} {
		t.Run(test.tool, func(t *testing.T) {
			activity := session.NewToolActivity(model.ToolCallContent{ToolName: test.tool, Input: test.input}, now)
			a.toolGroup = []session.ToolActivity{activity}
			summary := stripStyles(strings.Join(a.pane().rows, "\n"))
			if !strings.Contains(summary, test.title+"(") || strings.Contains(summary, "Running "+test.title) || strings.Count(summary, "(esc to interrupt)") != 1 {
				t.Fatalf("running tool summary %q", summary)
			}
			activity.Status = "succeeded"
			rows := a.view.cellRows(session.Cell{Kind: "tool", Tool: &activity})
			_, heading, _ := strings.Cut(stripStyles(rows[0]), " ")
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
	if !strings.Contains(stripStyles(rows), "Proofing (esc to interrupt)") {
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
	rows = strings.Join(a.pane().rows, "\n")
	if a.activity.retry != nil || strings.Count(rows, "Check the project layout.") != 1 || strings.Contains(rows, "Inspecting the workspace") {
		t.Fatalf("summary did not restore activity: %q", rows)
	}
	a.onRunEvent(runEvent{event: core.Event{Kind: "reasoning_end", Data: body}})
	a.onRunEvent(runEvent{event: core.Event{Kind: "reasoning_end", Data: body}})
	if rows = strings.Join(a.pane().rows, "\n"); strings.Contains(rows, "Check the project layout.") {
		t.Fatalf("summary remained after the stream ended: %q", rows)
	}
	if elapsedCompact(2*time.Hour+3*time.Minute+4*time.Second) != "2h 03m 04s" {
		t.Fatal("elapsed time format differs")
	}
	a.host.Config.TUI.ShowTooltips = new(false)
	a.activity.header = "Proofing"
	if got := stripStyles(a.activityRows(now.Add(65 * time.Second))[0]); !strings.HasSuffix(got, " Proofing") {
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
			a.view.output = &screen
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
			if a.stream != "" || a.streamID != "" || a.sawText || len(a.committedRows) != 0 || a.activity.quiet || a.activity.header == "Old title" {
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
