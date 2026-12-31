package terminal

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"clara/internal/selected/coding/code"
	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tui"
)

type delayedTurnModel struct {
	coding.DemoModel
	first bool
}

func TestPlanCompletionUsesToolGutterAndSavedDuration(t *testing.T) {
	p := painter{Screen: tui.Screen{Width: 80, Color: true}}
	turn := session.Turn{Internal: true, PlanCompleted: true, DurationMS: new(int64(900)), PlanDurationMS: new(int64(65000))}
	for _, resumed := range []bool{false, true} {
		cells := savedTurnCells(turn, resumed)
		if len(cells) != 1 || p.cellRows(cells[0])[0] != tui.Accent+"● Plan completed (1m 05s)"+tui.Reset {
			t.Fatalf("unexpected plan completion: %+v", cells)
		}
	}
	turn.PlanDurationMS = nil
	if got := p.cellRows(planCompletedCell(turn))[0]; got != tui.Accent+"● Plan completed"+tui.Reset {
		t.Fatalf("legacy completion: %q", got)
	}
	a := testApp(t)
	a.runHasPlan = true
	a.activity.start()
	if got := a.runStatus(&session.Plan{DurationMS: new(int64(65000))}); got != "Implementing plan · 1m 05s" {
		t.Fatalf("resumed timer: %q", got)
	}
}

func (m *delayedTurnModel) Stream(ctx context.Context, call model.Call) (model.StreamResponse, error) {
	if m.first {
		m.first = false
		time.Sleep(61 * time.Second)
	}
	return m.DemoModel.Stream(ctx, call)
}

func TestLongTurnKeepsPendingInputWithoutTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := testApp(t)
		a.conv.Host.Models = func(context.Context, string) (model.LanguageModel, error) {
			return &delayedTurnModel{first: true}, nil
		}
		if err := a.conv.ChangeModel(t.Context(), "demo", ""); err != nil {
			t.Fatal(err)
		}
		a.start("Long task")
		first := a.run
		if first == nil {
			t.Fatalf("could not start the long task: %s", a.view.Buffer.String())
		}
		if _, err := first.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		a.steer("Next task", false)
		for a.run != nil {
			a.onRunEvent(<-a.events)
		}
		text := a.view.Buffer.String()
		reply := strings.Index(text, "Demo response: Long task")
		next := strings.Index(text, "❯ Next task")
		if reply < 0 || reply >= next || strings.Contains(text, "Worked for ") {
			t.Fatalf("unexpected long-turn reply or pending input: %q", text)
		}
	})
}

func TestSavedTurnOmitsElapsedTime(t *testing.T) {
	turn := session.Turn{Status: "completed", DurationMS: new(int64(7384000)), Prompt: "Long task", Cells: []session.Cell{{Kind: "assistant", Text: "Done"}}}
	for _, resumed := range []bool{false, true} {
		cells := savedTurnCells(turn, resumed)
		if len(cells) != 2 || cells[0].Text != "Long task" || cells[1].Text != "Done" {
			t.Fatalf("unexpected saved turn with resumed=%v: %+v", resumed, cells)
		}
	}
}

func TestCompactionActivitySurvivesHistoryRebuild(t *testing.T) {
	a := testApp(t)
	a.view.Color = false
	a.stream = "A response before compression."
	a.onRunEvent(runEvent{event: core.Event{Kind: session.ContextCompactedKind, Data: []byte(`{"DurationMS":2785}`)}})
	a.view.message("assistant", "A response after compression.")
	if len(a.view.history) != 3 || a.view.history[1].Kind != session.ContextCompactedKind {
		t.Fatalf("compaction was not inserted between replies: %+v", a.view.history)
	}
	a.view.Width = 41
	a.view.rebuild()
	text := a.view.Buffer.String()
	if got := strings.Count(text, "Context compacted\r\n"); got != 1 {
		t.Fatalf("compaction appears %d times after rebuild: %q", got, text)
	}
	before, after := strings.Index(text, "before compression"), strings.Index(text, "after compression")
	if mark := strings.Index(text, "Context compacted"); before < 0 || before >= mark || mark >= after {
		t.Fatalf("compaction is outside the two replies: %q", text)
	}
	stored := session.Cell{Kind: session.ContextCompactedKind, Text: "Context compacted", Compaction: &session.Compaction{DurationMS: new(int64(2785))}}
	if got := a.view.cellRows(stored)[0]; got != "· Context compacted" {
		t.Fatalf("restored compaction row = %q", got)
	}
	a.onRunEvent(runEvent{snapshot: &session.Turn{Prompt: "Recover output", Cells: []session.Cell{
		{Kind: "assistant", Text: "A response before compression."}, stored,
	}}})
	if text := a.view.Buffer.String(); strings.Count(text, "Context compacted\r\n") != 1 || strings.Contains(text, "after compression") {
		t.Fatalf("gap recovery did not replace the live history with the saved marker: %q", text)
	}
	if got := a.view.cellRows(compactionCell())[0]; got != "· Context compacted" {
		t.Fatalf("missing compaction duration rendered as %q", got)
	}
}

func TestForkBoundarySeparatesInheritedAndNewMarkers(t *testing.T) {
	marker := func(afterTurn int, afterFork bool, millis int64) session.CompactionMarker {
		return session.CompactionMarker{AfterTurn: afterTurn, AfterFork: afterFork, Compaction: session.Compaction{DurationMS: &millis}}
	}
	boundaries := transcriptBoundaries(session.Meta{
		Parent: "session_parent", ForkPoint: &session.ForkPoint{AfterTurn: 2, Title: " parent\n会话\x00  "},
	}, []session.CompactionMarker{marker(1, false, 1300), marker(2, false, 2300), marker(2, true, 3300), marker(3, false, 4300)}, []session.GoalMarker{
		{AfterTurn: 2, Cell: session.Cell{Kind: session.GoalUpdatedKind, Text: "Goal completed"}},
		{AfterTurn: 2, AfterFork: true, Cell: session.Cell{Kind: session.GoalUpdatedKind, Text: "Goal started"}},
	}, nil)
	for i, want := range [][]string{
		nil,
		{"Context compacted"},
		{"Context compacted", "Goal completed", "parent 会话", "Context compacted", "Goal started"},
		{"Context compacted"},
		nil,
	} {
		var labels []string
		for _, cell := range boundaries(i) {
			labels = append(labels, transcriptCellText(cell))
		}
		if !slices.Equal(labels, want) {
			t.Fatalf("boundary %d = %v, want %v", i, labels, want)
		}
	}
	legacy := transcriptBoundaries(session.Meta{Parent: "session_legacy"}, nil, nil, nil)
	if got := legacy(0); len(got) != 1 || got[0].Kind != threadForkedKind || got[0].Text != "session_legacy" {
		t.Fatalf("legacy branch lost source: %+v", got)
	}
	for _, width := range []int{1, 14, 26, 60} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			p := painter{Screen: tui.Screen{Width: width}}
			rows := p.messageRows(threadForkedKind, "会话来源\nwith some details")
			if tui.Width(rows[0]) > width || strings.ContainsAny(rows[0], "\n\x1b") {
				t.Fatalf("fork row exceeds terminal or contains controls: %q", rows[0])
			}
			if width == 60 && (!strings.HasPrefix(rows[0], "──") || !strings.Contains(rows[0], "Forked from 会话来源 with some details") || !strings.HasSuffix(rows[0], "──")) {
				t.Fatalf("fork row lacks label or rules: %q", rows[0])
			}
		})
	}
}
