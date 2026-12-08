package session

import "testing"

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
