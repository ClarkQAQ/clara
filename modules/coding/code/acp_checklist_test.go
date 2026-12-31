package coding

import (
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tool/plan"
)

func TestACPChecklistRemainsSeparateFromTools(t *testing.T) {
	turn := session.Turn{Cells: []session.Cell{
		{Kind: "tool", Tool: &session.ToolActivity{Name: "clara__plan__update", Status: "succeeded"}},
		{Kind: session.ChecklistKind, Checklist: &plan.State{Steps: []plan.Step{{Step: "Verify", Status: "completed"}}}},
		{Kind: "tool", Tool: &session.ToolActivity{Name: "clara__plan__update", Status: "failed", Error: "Invalid plan"}},
	}}
	cells := turnView(turn, nil).Cells
	if len(cells) != 2 || cells[0].Tool.Status != "succeeded" || cells[1].Tool.Error != "Invalid plan" {
		t.Fatalf("unexpected ACP transcript: %+v", cells)
	}
}
