package code

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
	plantool "clara/pkg/tool/plan"
)

func TestPlanTimeAcrossCheckpointsPauseAndReopen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, home := t.Context(), t.TempDir()
		plan := Plan{ID: "run_proposal", Source: "session_plan", Status: PlanAwaitingApproval}
		store := New(home, Meta{Project: "/project", PendingPlan: &plan})
		defer func() { store.Close() }()
		state := core.State{ID: plan.Source}
		save := func(kind, data string) {
			t.Helper()
			state.Revision++
			state.Events = append(state.Events, core.Event{Sequence: state.Revision, RunID: state.ActiveRun,
				At: time.Now(), Kind: kind, Data: json.RawMessage(data)})
			if kind == "run.cancelled" || kind == "run.completed" {
				state.ActiveRun = ""
			}
			if err := store.Save(ctx, state); err != nil {
				t.Fatal(err)
			}
		}
		start := func(id string, approval bool) {
			ctx = WithPlanExecution(t.Context(), PlanExecution{Plan: plan, Approval: approval})
			state.ActiveRun = id
			state.Messages = append(state.Messages, model.NewUserMessage("Work"))
			save("run.started", "null")
		}
		check := func(want int64) {
			t.Helper()
			p := store.Meta().Plan
			if p == nil || p.DurationMS == nil || *p.DurationMS != want || p.ExecutionDuration(time.Now()).Milliseconds() != want {
				t.Fatalf("expected %d ms, got %+v", want, p)
			}
		}
		start("run_first", true)
		time.Sleep(1500 * time.Millisecond)
		save("runtime", `{"phase":"waiting","wake_at":1}`)
		time.Sleep(time.Hour)
		check(1500)
		save("runtime", `{"phase":"running"}`)
		time.Sleep(250 * time.Millisecond)
		if _, err := store.PausePlan(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		save("run.cancelled", "null")
		check(1750)
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(24 * time.Hour)
		reopened, err := Open(home, plan.Source, "/project")
		if err != nil {
			t.Fatal(err)
		}
		store = reopened
		check(1750)
		start("run_second", false)
		time.Sleep(3 * time.Second)
		if err := store.UpdateTrackedPlan(ctx, plan.ID, plantool.Update{Outcome: PlanCompleted,
			Summary: "Verified", Steps: []plantool.Step{{Step: "Test", Status: "completed"}}}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(250 * time.Millisecond)
		save("run.completed", "null")
		time.Sleep(time.Hour)
		check(5000)
		turn, err := store.ReadTurn(1)
		if err != nil || !turn.PlanCompleted || turn.PlanDurationMS == nil || *turn.PlanDurationMS != 5000 ||
			turn.DurationMS == nil || *turn.DurationMS != 3250 {
			t.Fatalf("finished turn: %+v, %v", turn, err)
		}
	})
}

func TestChecklistSnapshots(t *testing.T) {
	const first = `{"plan":[{"step":"Run checks","status":"in_progress"}]}`
	const last = `{"plan":[{"step":"Run checks","status":"completed"}]}`
	var turn Turn
	emit := func(kind, body string) {
		turn.collect([]core.Event{{Sequence: turn.Cursor + 1, Kind: kind, Data: json.RawMessage(body)}})
	}
	emit(ChecklistKind, first)
	emit("tool.activity", `{"call_id":"broken","name":"clara__plan__update","status":"failed","error":"missing status"}`)
	emit(ChecklistKind, first)
	for _, invalid := range []string{`{`, `{}`, `{"plan":[]}`, `{"plan":[{"step":"  ","status":"completed"}]}`, `{"plan":[{"step":"Run","status":"unknown"}]}`} {
		emit(ChecklistKind, invalid)
	}
	emit(ChecklistKind, last)
	emit(ChecklistKind, `{"explanation":"Verified","plan":[{"step":"Run checks","status":"completed"}]}`)
	if len(turn.Cells) != 3 || turn.Cells[0].Checklist.Steps[0].Status != "in_progress" ||
		turn.Cells[1].Tool.Error != "missing status" || turn.Cells[2].Checklist.Steps[0].Status != "completed" {
		t.Fatalf("unexpected snapshots: %+v", turn.Cells)
	}
	total := 0
	for _, cell := range turn.Cells {
		total += cell.DisplayBytes()
	}
	if turn.Bytes != total || total <= len("missing status") {
		t.Fatalf("display bytes = %d, want %d", turn.Bytes, total)
	}
}

func TestChecklistTranscriptBudget(t *testing.T) {
	plan := plantool.State{Steps: make([]plantool.Step, 64)}
	for i := range plan.Steps {
		plan.Steps[i] = plantool.Step{Step: strings.Repeat("x", 1024), Status: "pending"}
	}
	data, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	var turn Turn
	turn.appendChecklist(data)
	if len(turn.Cells) != 1 || len(turn.Cells[0].Checklist.Steps) != 64 || turn.Bytes <= 16<<10 {
		t.Fatal("structured checklist was truncated at the plain text limit")
	}
	turn.Bytes = maxDisplayBytes - 1
	for range 2 {
		turn.appendChecklist([]byte(`{"plan":[{"step":"Check result","status":"completed"}]}`))
	}
	if len(turn.Cells) != 2 || turn.Cells[1].Kind != ChecklistKind || turn.Bytes <= maxDisplayBytes {
		t.Fatal("a long turn lost its final checklist")
	}
}

func TestTurnPlanOutcomeSurvivesReopen(t *testing.T) {
	for _, tc := range []struct {
		run, outcome string
		completed    bool
	}{
		{"completed", PlanCompleted, true},
		{"completed", PlanBlocked, false},
		{"completed", "", false},
		{"failed", PlanCompleted, false},
		{"cancelled", PlanCompleted, false},
	} {
		t.Run(tc.run+"-"+tc.outcome, func(t *testing.T) {
			ctx, home := t.Context(), t.TempDir()
			plan := Plan{ID: "run_proposal", Source: "session_plan", Status: PlanAwaitingApproval}
			store := New(home, Meta{Project: "/project", PendingPlan: &plan})
			defer store.Close()
			state := core.State{ID: plan.Source, Revision: 1, ActiveRun: "run_execution",
				Messages: []model.Message{model.NewUserMessage("Please implement the plan.")},
				Events:   []core.Event{{Sequence: 1, RunID: "run_execution", Kind: "run.started"}},
			}
			if err := store.Save(WithPlanExecution(ctx, PlanExecution{Plan: plan, Approval: true}), state); err != nil {
				t.Fatal(err)
			}
			steps := []plantool.Step{{Step: "Inspect", Status: "completed"}}
			update := plantool.Update{Steps: steps, Outcome: tc.outcome}
			if tc.outcome != "" {
				update.Summary = "Checked the output."
			}
			if err := store.UpdateTrackedPlan(ctx, plan.ID, update); err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(plantool.State{Steps: steps})
			if err != nil {
				t.Fatal(err)
			}
			state.Events = append(state.Events, core.Event{Sequence: 2, RunID: state.ActiveRun, Kind: ChecklistKind, Data: raw})
			state.Revision++
			if err := store.Save(ctx, state); err != nil {
				t.Fatal(err)
			}
			active := store.ActiveTurn()
			if active.PlanCompleted || len(active.Cells) != 1 || active.Cells[0].Checklist == nil {
				t.Fatalf("active turn: %+v", active)
			}
			active.Cells[0].Checklist.Steps[0].Step = "Changed copy"
			state.Events = append(state.Events, core.Event{Sequence: 3, RunID: state.ActiveRun, Kind: "run." + tc.run})
			state.ActiveRun = ""
			state.Revision++
			if err := store.Save(ctx, state); err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			restored, err := Open(home, state.ID, "/project")
			if err != nil {
				t.Fatal(err)
			}
			defer restored.Close()
			turn, err := restored.ReadTurn(0)
			if err != nil || turn.PlanCompleted != tc.completed || turn.Cells[0].Checklist.Steps[0] != steps[0] {
				t.Fatalf("restored turn = %+v, %v", turn, err)
			}
		})
	}
}
