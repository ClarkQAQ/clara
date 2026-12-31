package code

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/util/errs"
)

func TestAdoptOnlyIncompleteHistoricalWorkflow(t *testing.T) {
	turn := Turn{ID: "run_proposal", Planning: true, Status: "completed", Prompt: "Verify the result", Cells: []Cell{
		{Kind: "assistant", Text: "The implementation steps are below."},
		{Kind: ProposedPlanKind, Text: "# Verify the result"},
	}}
	meta := Meta{ID: "session_fixture"}
	meta.adoptLegacyPlan(turn)
	if meta.Plan != nil || meta.PendingPlan == nil || meta.PendingPlan.ID != turn.ID {
		t.Fatalf("historical proposal was not restored as pending only: %+v", meta)
	}
	meta.PendingPlan = nil
	meta.adoptLegacyPlan(turn)
	if meta.PendingPlan != nil {
		t.Fatal("a discarded historical proposal was restored again")
	}

	turn.Planning = false
	other := Meta{ID: "session_other"}
	other.adoptLegacyPlan(turn)
	if other.PendingPlan != nil {
		t.Fatal("an ordinary turn was treated as a historical proposal")
	}
}

func savePlanningReply(t *testing.T, store *Store, reply string) {
	t.Helper()
	ctx := WithPlanning(t.Context())
	state := core.State{ID: "session_test", Revision: 1, ActiveRun: "run_planning",
		Messages: []model.Message{model.NewUserMessage("Plan the task")}}
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ProposePlan(ctx); !errors.Is(err, errs.ErrBusy) {
		t.Fatalf("offered a plan while running: %v", err)
	}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: reply}}}}
	state.Revision++
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(model.Response{FinishReason: model.FinishReasonStop, Content: model.ResponseContent{model.TextContent{Text: reply}}})
	if err != nil {
		t.Fatal(err)
	}
	state.Events = []core.Event{{Sequence: 1, RunID: state.ActiveRun, Kind: "step.completed", Data: data},
		{Sequence: 2, RunID: state.ActiveRun, Kind: "run.completed"}}
	state.Messages = append(state.Messages, state.Staged...)
	state.ActiveRun, state.Staged = "", nil
	state.Revision++
	if err := store.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
}

func TestProposePlanPreservesHistoryAndForks(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	store := New(home, Meta{Project: "/test", PlanMode: new(true)})
	defer store.Close()
	document := "# Plan\n\n" + strings.Repeat("x", 256<<10) + "\nVerify the output."
	savePlanningReply(t, store, document)
	before, err := store.Load(ctx, store.Meta().ID)
	if err != nil {
		t.Fatal(err)
	}
	sibling, err := store.Fork(ctx, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer sibling.Close()
	if got, err := store.ProposePlan(ctx); err != nil || got != document {
		t.Fatalf("converted %d bytes, want %d: %v", len(got), len(document), err)
	}
	if _, err := store.ProposePlan(ctx); !errors.Is(err, errs.ErrConflict) {
		t.Fatalf("repeated conversion: %v", err)
	}
	if after, err := store.Load(ctx, store.Meta().ID); err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("proposal changed the model checkpoint: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(home, before.ID, "/test")
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	pending := restored.Meta().PendingPlan
	if pending == nil || pending.ID != "run_planning" || pending.Source != before.ID || pending.Objective != "Plan the task" {
		t.Fatalf("restored proposal: %+v", pending)
	}
	if _, got, err := restored.PlanDocument(ctx, pending.ID, true); err != nil || got != document {
		t.Fatalf("restored %d bytes of the plan: %v", len(got), err)
	}
	if _, err := restored.DiscardPlan(pending.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.ProposePlan(ctx); !errors.Is(err, errs.ErrConflict) {
		t.Fatalf("restored a dismissed proposal: %v", err)
	}
	branch, err := restored.Fork(ctx, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer branch.Close()
	for _, view := range []*Store{restored, branch, sibling} {
		want := ProposedPlanKind
		if view == sibling {
			want = "assistant"
		}
		hits, err := view.Search(ctx, appwire.SearchQuery{Query: "Verify the output."})
		if err != nil || len(hits.Matches) != 1 {
			t.Fatalf("converted plan text: %+v, %v", hits, err)
		}
		message := readOriginal(t, view, hits.Matches[0].Position()).Message
		if (message.Kind == ProposedPlanKind) != (want == ProposedPlanKind) {
			t.Fatalf("converted plan kind leaked across branches: %v", message.Kind)
		}
		turn, err := view.ReadTurn(0)
		if err != nil || len(turn.Cells) != 1 || turn.Cells[0].Kind != want {
			t.Fatalf("stored turn should display %q: %v", want, err)
		}
		meta, page, _, err := HistoryPage(ctx, home, view.Meta().ID, -1)
		if err != nil || meta.PendingPlan != nil || len(page) != 1 || page[0].Cells[0].Kind != want {
			t.Fatalf("paged turn should display %q: %v", want, err)
		}
	}
	rewound, err := restored.Fork(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer rewound.Close()
	if rewound.Meta().ConvertedPlans != nil {
		t.Fatal("rewound branch kept a conversion past the fork point")
	}
}

func TestConvertedPlanTransfer(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	original := New(home, Meta{Project: "/test", PlanMode: new(true)})
	defer original.Close()
	const reply = "# Plan\n\n- Verify the output."
	savePlanningReply(t, original, reply)
	if _, err := original.ProposePlan(ctx); err != nil {
		t.Fatal(err)
	}
	plan := *original.Meta().PendingPlan
	if err := original.Close(); err != nil {
		t.Fatal(err)
	}
	fresh := New(home, Meta{Project: "/test", PlanMode: new(true)})
	defer fresh.Close()
	state := core.State{ID: "session_fresh", Revision: 1, ActiveRun: "run_fresh", Messages: []model.Message{model.NewUserMessage("Implement.")}}
	if err := fresh.Save(WithPlanExecution(ctx, PlanExecution{Approval: true, Plan: plan}), state); err != nil {
		t.Fatal(err)
	}
	if _, got, err := fresh.PlanDocument(ctx, plan.ID, false); err != nil || got != reply {
		t.Fatalf("transferred plan: %q, %v", got, err)
	}
	meta, turns, _, err := HistoryPage(ctx, home, plan.Source, -1)
	if err != nil || meta.PendingPlan != nil || len(turns) != 1 || turns[0].Cells[0].Kind != ProposedPlanKind {
		t.Fatalf("transfer changed source display or retained approval: %v", err)
	}
}

func TestProposePlanOnlyAcceptsOrdinaryFinalPlanningReply(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		name, text string
		mode, late bool
	}{
		{"disabled", "Draft", false, false},
		{"empty", "  \n", true, false},
		{"late user input", "Draft", true, true},
		{"already proposed", "<proposed_plan>\n# Plan\n</proposed_plan>\nAfter", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := New(t.TempDir(), Meta{Project: "/test", PlanMode: new(tc.mode)})
			defer store.Close()
			savePlanningReply(t, store, tc.text)
			if tc.late {
				if err := store.RecordInput("run_planning", "Change the task"); err != nil {
					t.Fatal(err)
				}
			}
			if pending := store.Meta().PendingPlan; pending != nil {
				if _, err := store.DiscardPlan(pending.ID); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := store.ProposePlan(ctx); !errors.Is(err, errs.ErrConflict) {
				t.Fatalf("unexpected conversion: %v", err)
			}
		})
	}
}

func TestLegacyPlanCandidate(t *testing.T) {
	turn := Turn{Planning: true, Status: "completed", Cells: []Cell{{Kind: "assistant", Text: "Progress"}, {Kind: "assistant", Text: "Final answer"}}}
	if index, doc := turn.planCandidate(); index != 1 || doc != "Final answer" {
		t.Fatalf("unexpected legacy plan candidate: %d %q", index, doc)
	}
	for _, state := range []string{"", "failed", "cancelled"} {
		turn.Status = state
		if _, doc := turn.planCandidate(); doc != "" {
			t.Fatalf("proposed a %q turn", state)
		}
	}
	turn.Status = "completed"
	turn.Planning = false
	if _, doc := turn.planCandidate(); doc != "" {
		t.Fatal("ordinary execution offered as a plan")
	}
	turn.Planning = true
	turn.PlanCandidate = new("")
	if _, doc := turn.planCandidate(); doc != "" {
		t.Fatal("empty final step reused a previous reply")
	}
	turn.PlanCandidate = nil
	turn.Cells[1].Text += "\n[Display truncated. Full messages remain in session context.]"
	if _, doc := turn.planCandidate(); doc != "" {
		t.Fatalf("proposed a truncated historical answer: %q", doc)
	}
}
