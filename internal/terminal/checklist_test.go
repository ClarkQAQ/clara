package terminal

import (
	"strings"
	"testing"
	"time"

	session "clara/internal/store/code"
	"clara/pkg/core"
	"clara/pkg/tool"
)

func TestChecklistUpdatesAndPanel(t *testing.T) {
	a := testApp(t)
	a.run = &core.Run{ID: "checklist"}
	a.view.animate = new(false)
	a.editor.replace("unfinished draft")
	a.submit("/checklist")
	if a.picker != nil || a.hint != "No checklist yet" {
		t.Fatal("empty checklist opened a picker")
	}
	update := func(data string) {
		a.onRunEvent(runEvent{event: core.Event{Kind: session.ChecklistKind, Data: []byte(data)}})
	}
	update(`{"plan":[{"step":"Inspect","status":"in_progress"},{"step":"Verify","status":"pending"}]}`)
	a.submit("/checklist")
	first := strings.Join(a.pane().rows, "\n")
	if !strings.Contains(first, "• Inspect") || !strings.Contains(first, "○ Verify") {
		t.Fatalf("initial checklist %q", first)
	}
	update(`{"plan":[{"step":"Inspect","status":"completed"},{"step":"Verify","status":"in_progress"}]}`)
	update(`{"plan":[{"step":"Inspect","status":"completed"},{"step":"Verify","status":"in_progress"}],"explanation":"Only status changed"}`)
	if rows := strings.Join(a.pane().rows, "\n"); !strings.Contains(rows, "Checklist 1/2 · Version 2/2") || !strings.Contains(rows, "✓ Inspect") {
		t.Fatalf("not following the latest version %q", rows)
	}
	a.handle(key{code: "left"})
	update(`{"plan":[{"step":"Inspect","status":"completed"},{"step":"Verify","status":"completed"}]}`)
	if rows := strings.Join(a.pane().rows, "\n"); !strings.Contains(rows, "Version 1/3") || !strings.Contains(rows, "○ Verify") {
		t.Fatalf("older version changed during live update %q", rows)
	}
	a.handle(key{code: "right"})
	a.handle(key{code: "escape"})
	if a.picker != nil || a.editor.text != "unfinished draft" || a.run == nil {
		t.Fatal("leaving checklist lost editor or run state")
	}
	if strings.Contains(a.view.buf.String(), "\x1b[3J") || a.reflow {
		t.Fatal("updating a checklist cleared scrollback")
	}
	a.view.message("assistant", "Verified")
	a.commitChecklist(session.ChecklistKind)
	a.view.message(planCompletedKind, planCompletedLabel)
	a.view.rebuild()
	rendered := a.view.buf.String()
	if !strings.Contains(rendered, "▸ Checklist 0/2") || !strings.Contains(rendered, "▸ Checklist 1/2") ||
		strings.Count(rendered, "✓ Verify") != 1 || !strings.Contains(rendered, "Verified") ||
		strings.Index(rendered, "✓ Verify") > strings.Index(rendered, "Verified") ||
		strings.Index(rendered, "Verified") > strings.Index(rendered, planCompletedLabel) {
		t.Fatalf("final transcript %q", rendered)
	}
}

func TestChecklistRecoveryAndToolVisibility(t *testing.T) {
	a := testApp(t)
	activity := session.ToolActivity{Name: "update_plan", CallID: "call", Status: "running"}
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
	first := &tool.PlanState{Steps: []tool.PlanStep{{Step: "Inspect", Status: "in_progress"}}}
	next := &tool.PlanState{Steps: []tool.PlanStep{{Step: "Inspect", Status: "completed"}}}
	turn := session.Turn{Cells: []session.Cell{
		{Kind: "tool", Tool: &activity},
		{Kind: session.ChecklistKind, Checklist: first},
		{Kind: "tool", Tool: &failure},
		{Kind: session.ChecklistKind, Checklist: next},
	}}
	a.reloadRunDisplay(&turn)
	a.openChecklist()
	if a.checklist != next || a.picker == nil || len(a.picker.checklists) != 2 || a.picker.selected != 1 {
		t.Fatal("lost snapshot versions after an event gap")
	}
	if len(a.view.history) != 3 || a.view.history[0].Kind != checklistSummaryKind || a.view.history[1].Tool == nil || a.view.history[2].Kind != checklistLiveKind {
		t.Fatalf("unexpected recovered history %+v", a.view.history)
	}
	for _, cell := range displayCells(session.Turn{Cells: turn.Cells[:1]}) {
		if cell.Tool == &activity {
			return
		}
	}
	t.Fatal("legacy tool record hidden without a checklist")
}

func TestPlanTimerAndChecklistLayout(t *testing.T) {
	a := testApp(t)
	a.run, a.runHasPlan = &core.Run{ID: "approved"}, true
	now := time.Now()
	a.activity.start(now.Add(-90 * time.Second))
	a.activity.pause(now.Add(-7 * time.Second))
	for mode, icon := range map[string]string{"": "💡", core.Persistent: "∞"} {
		if err := a.conv.Store.SetRuntimeMode(mode); err != nil {
			t.Fatal(err)
		}
		rows := a.activityRows(now)
		label := icon + " Implementing plan · 1m 23s"
		if len(rows) != 2 || rows[0] != strings.Repeat(" ", (a.view.width-widthOf(label))/2)+label || rows[1] != "" {
			t.Fatalf("timer %q", rows)
		}
	}
	a.updateChecklist(&tool.PlanState{Steps: []tool.PlanStep{
		{Step: strings.Repeat("检查界面 👩‍💻 ", 22), Status: "completed"},
		{Step: "回归验证", Status: "in_progress"},
	}})
	a.openChecklist()
	for _, width := range []int{1, 3, 7, 16, 26, 40} {
		a.view.width, a.view.height = width, 7
		a.handle(key{code: "end"})
		panel := a.pane().rows
		if len(panel) > a.view.contentHeight() || a.picker.scroll == 0 {
			t.Fatalf("panel did not scroll at %d: %q", width, panel)
		}
		if width >= 16 && (!strings.Contains(panel[0], "1/1") || !strings.Contains(panel[len(panel)-1], "Esc")) {
			t.Fatalf("missing version or exit key at %d: %q", width, panel)
		}
		for _, rows := range [][]string{panel, a.activityRows(now), a.view.liveChecklistRows(a.checklist, now, 3)} {
			for _, row := range rows {
				if widthOf(row) > width || strings.Contains(row, "\x1b") {
					t.Fatalf("invalid plain row for width %d: %q", width, row)
				}
			}
		}
	}
}
