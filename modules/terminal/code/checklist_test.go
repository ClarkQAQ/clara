package terminal

import (
	"strings"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core"
	"clara/pkg/tool/plan"
	"clara/pkg/tui"
)

func TestChecklistUpdatesAndPanel(t *testing.T) {
	a := testApp(t)
	a.run = &core.Run{ID: "checklist"}
	a.stopRun = func() {}
	a.view.animate = new(false)
	a.editor.replace("unfinished draft")
	a.submit("/plan checklist")
	if a.picker != nil || a.hint != "No checklist yet" {
		t.Fatal("empty checklist opened a picker")
	}
	update := func(data string) {
		a.onRunEvent(runEvent{event: core.Event{Kind: session.ChecklistKind, Data: []byte(data)}})
	}
	update(`{"plan":[{"step":"Inspect","status":"in_progress"},{"step":"Verify","status":"pending"}]}`)
	a.submit("/plan checklist")
	first := strings.Join(a.pane().Rows, "\n")
	if !strings.Contains(first, "• Inspect") || !strings.Contains(first, "○ Verify") {
		t.Fatalf("initial checklist %q", first)
	}
	update(`{"plan":[{"step":"Inspect","status":"completed"},{"step":"Verify","status":"in_progress"}]}`)
	update(`{"plan":[{"step":"Inspect","status":"completed"},{"step":"Verify","status":"in_progress"}],"explanation":"Only status changed"}`)
	if rows := strings.Join(a.pane().Rows, "\n"); !strings.Contains(rows, "Checklist 1/2 · Version 2/2") || !strings.Contains(rows, "✓ Inspect") {
		t.Fatalf("not following the latest version %q", rows)
	}
	a.handle(tui.Key{Code: "left"})
	update(`{"plan":[{"step":"Inspect","status":"completed"},{"step":"Verify","status":"completed"}]}`)
	if rows := strings.Join(a.pane().Rows, "\n"); !strings.Contains(rows, "Version 1/3") || !strings.Contains(rows, "○ Verify") {
		t.Fatalf("older version changed during live update %q", rows)
	}
	a.handle(tui.Key{Code: "right"})
	a.handle(tui.Key{Code: "escape"})
	if a.picker != nil || a.editor.text != "unfinished draft" || a.run == nil {
		t.Fatal("leaving checklist lost editor or run state")
	}
	if strings.Contains(a.view.Buffer.String(), "\x1b[3J") || a.reflow {
		t.Fatal("updating a checklist cleared scrollback")
	}
	a.view.message("assistant", "Verified")
	a.onRunEvent(runEvent{done: true, event: core.Event{Kind: "run.completed"}})
	rendered := a.view.Buffer.String()
	if a.reflow || a.checklist != nil || strings.Count(rendered, "Inspect") != 3 ||
		!strings.Contains(rendered, "◌ Inspect") || !strings.Contains(rendered, "○ Verify") ||
		strings.Count(rendered, "◌ Verify") != 1 || strings.Count(rendered, "✓ Verify") != 1 ||
		strings.Index(rendered, "✓ Verify") > strings.Index(rendered, "Verified") {
		t.Fatalf("final transcript %q", rendered)
	}
	a.view.rebuild()
	if !strings.HasSuffix(a.view.Buffer.String(), rendered) {
		t.Fatalf("reflow changed the checklist transcript %q", a.view.Buffer.String())
	}
}

func TestChecklistRecoveryAndToolVisibility(t *testing.T) {
	a := testApp(t)
	activity := session.ToolActivity{Name: "clara__plan__update", CallID: "call", Status: "running"}
	a.onToolActivity(activity)
	activity.Status = "succeeded"
	a.onToolActivity(activity)
	if len(a.toolGroup) != 0 || len(a.view.history) != 0 {
		t.Fatal("successful checklist tool was shown twice")
	}
	failure := activity
	failure.CallID, failure.Status, failure.Error = "other", "failed", "invalid step"
	a.onToolActivity(failure)
	if len(a.view.history) != 1 || a.view.history[0].Tool == nil || !resumeTranscriptCell(a.view.history[0]) {
		t.Fatal("checklist tool failure was hidden")
	}
	first := &plan.State{Steps: []plan.Step{{Step: "Inspect", Status: "in_progress"}}}
	next := &plan.State{Steps: []plan.Step{{Step: "Inspect", Status: "completed"}}}
	turn := session.Turn{Cells: []session.Cell{
		{Kind: "tool", Tool: &activity},
		{Kind: session.ChecklistKind, Checklist: first},
		{Kind: "tool", Tool: &failure},
		{Kind: session.ChecklistKind, Checklist: next},
	}}
	a.reloadRunDisplay(&turn)
	a.onRunEvent(runEvent{event: core.Event{Kind: session.ChecklistKind, Data: []byte(`{"plan":[{"step":"Inspect","status":"completed"}]}`)}})
	a.openChecklist()
	if a.checklist != next || a.picker == nil || len(a.picker.checklists) != 2 || a.picker.selected != 1 {
		t.Fatal("lost snapshot versions after an event gap")
	}
	if len(a.view.history) != 3 || a.view.history[0].Checklist != first || a.view.history[1].Tool == nil || a.view.history[2].Checklist != next {
		t.Fatalf("unexpected recovered history %+v", a.view.history)
	}
	if rows := a.view.Buffer.String(); strings.Count(rows, "◌ Inspect") != 1 || strings.Count(rows, "✓ Inspect") != 1 {
		t.Fatalf("recovered checklist rows %q", rows)
	}
	for _, cell := range displayCells(session.Turn{Cells: turn.Cells[:1]}) {
		if cell.Tool == &activity {
			return
		}
	}
	t.Fatal("legacy tool record hidden without a checklist")
}

func TestChecklistScriptPreview(t *testing.T) {
	p := painter{Screen: tui.Screen{Width: 80}}
	update := session.ToolActivity{Name: "clara__plan__update", Status: "succeeded", Output: "Plan updated."}
	script := session.ToolActivity{Name: "codemode", Status: "succeeded", Arguments: "await tools.clara__plan__update(plan)"}
	render := func(calls ...session.ToolActivity) string {
		return strings.Join(p.scriptRows(script, calls, time.Time{}), "\n")
	}
	if got := render(update); got != "" {
		t.Fatalf("repeated the plan in the script preview: %q", got)
	}
	script.Output = update.Output
	if got := render(update, update); got != "" {
		t.Fatalf("repeated the plan acknowledgement: %q", got)
	}
	p.outputsExpanded = true
	if got := render(update); !strings.Contains(got, script.Arguments) || !strings.Contains(got, update.Output) {
		t.Fatalf("expanded view lost the tool call: %q", got)
	}
	p.outputsExpanded = false
	if render(update, session.ToolActivity{Name: "read", Status: "succeeded"}) == "" {
		t.Fatal("mixed script hidden")
	}
	script.Output = "verification result"
	if got := render(update); !strings.Contains(got, script.Output) {
		t.Fatalf("extra script output hidden: %q", got)
	}
	script.Output = ""
	update.Status, update.Error = "failed", "invalid step"
	if got := render(update); !strings.Contains(got, update.Error) {
		t.Fatalf("failed checklist update hidden: %q", got)
	}
}

func TestChecklistLayout(t *testing.T) {
	a := testApp(t)
	a.run, a.runHasPlan = &core.Run{ID: "approved"}, true
	now := time.Now()
	a.activity.start()
	a.updateChecklist(&plan.State{Steps: []plan.Step{
		{Step: strings.Repeat("检查界面 👩‍💻 ", 22), Status: "completed"},
		{Step: "回归验证", Status: "in_progress"},
	}})
	a.openChecklist()
	for _, width := range []int{1, 3, 7, 16, 26, 40} {
		a.view.Width, a.view.Height = width, 7
		a.handle(tui.Key{Code: "end"})
		panel := a.pane().Rows
		if len(panel) > a.view.ContentHeight() || a.picker.scroll == 0 {
			t.Fatalf("panel did not scroll at %d: %q", width, panel)
		}
		if width >= 16 && (!strings.Contains(panel[0], "1/1") || !strings.Contains(panel[len(panel)-1], "Esc")) {
			t.Fatalf("missing version or exit key at %d: %q", width, panel)
		}
		for _, rows := range [][]string{panel, a.activityRows(now), a.view.cellRows(a.view.history[0])} {
			for _, row := range rows {
				if tui.Width(row) > width || strings.Contains(row, "\x1b") {
					t.Fatalf("invalid plain row for width %d: %q", width, row)
				}
			}
		}
	}
}

func TestChecklistScrollsWithTranscript(t *testing.T) {
	a := testApp(t)
	a.host.Config.TUI.PagerLines = new(17)
	a.run, a.runHasPlan = &core.Run{ID: "approved"}, true
	a.activity.start()
	a.view.animate = new(false)
	screen := newScreen(72, 18)
	a.view.Width, a.view.Height, a.view.Output = screen.width, screen.height, screen
	a.stream = "Earlier work."
	a.updateChecklist(&plan.State{Steps: []plan.Step{
		{Step: "Inspect files", Status: "completed"},
		{Step: "Verify changes", Status: "in_progress"},
	}})
	frame := func() string {
		t.Helper()
		if err := a.draw(); err != nil {
			t.Fatal(err)
		}
		lines := screen.lines()
		if !screen.visible || !strings.HasPrefix(lines[screen.y], "❯ ") || lines[screen.y-2] != "" {
			t.Fatalf("misplaced composer (cursor %d):\n%s", screen.y, strings.Join(lines, "\n"))
		}
		return strings.Join(lines, "\n")
	}
	if got := frame(); !strings.Contains(got, "Earlier work.\n\n  ✓ Inspect files\n  ◌ Verify changes\n\n• "+a.activity.header) {
		t.Fatalf("checklist not at the update position:\n%s", got)
	}
	shell := session.ToolActivity{Name: "shell", Title: "Shell", CallID: "check", Detail: "run checks", Status: "running"}
	a.onToolActivity(shell)
	if got := frame(); strings.Count(got, "Verify changes") != 1 || strings.Index(got, "Verify changes") > strings.Index(got, "Shell(run checks)") {
		t.Fatalf("tool output did not follow the checklist:\n%s", got)
	}
	shell.Output = strings.Repeat("test output\n", 20) + "last output"
	a.onToolActivity(shell)
	a.toggleOutputs()
	if got := strings.Join(a.view.pager.index.Rows(), "\n"); !strings.Contains(got, "last output") || strings.Contains(got, "Verify changes") || strings.Contains(got, "Inspect files") {
		t.Fatalf("checklist stayed on screen after scrolling:\n%s", got)
	}
	a.handle(tui.Key{Code: "left"})
	if got := strings.Join(a.view.pager.index.Rows(), "\n"); !strings.Contains(got, "Verify changes") || !strings.Contains(got, "Inspect files") {
		t.Fatalf("missing earlier checklist:\n%s", got)
	}
}

func TestShortScreenUsesChecklistSpaceForToolOutput(t *testing.T) {
	a := testApp(t)
	a.run, a.runHasPlan = &core.Run{ID: "approved"}, true
	a.view.Width, a.view.Height = 42, 10
	a.updateChecklist(&plan.State{Steps: []plan.Step{
		{Step: "Inspect", Status: "completed"},
		{Step: "Build", Status: "completed"},
		{Step: "Verify", Status: "in_progress"},
		{Step: "Report", Status: "pending"},
	}})
	a.onToolActivity(session.ToolActivity{
		Name: "shell", Title: "Shell", CallID: "probe", Detail: "run checks", Status: "running", Output: "one\ntwo\nlatest",
	})
	for height := 10; height > 0; height-- {
		a.view.Height = height
		view := a.pane()
		text := strings.Join(view.Rows, "\n")
		if len(view.Rows) > a.view.ContentHeight() || view.Cursor == nil ||
			!strings.HasPrefix(view.Rows[view.Cursor.Row], "❯ ") ||
			strings.Contains(text, "Checklist") || strings.Contains(text, "Verify") ||
			height >= 7 && !strings.Contains(text, "latest") ||
			height >= 8 && !strings.Contains(text, "two") {
			t.Fatalf("height %d:\n%s", height, text)
		}
	}
}
