package coding

import (
	"testing"

	session "clara/internal/store/code"
	"clara/pkg/tool"
)

func TestACPChecklistRemainsSeparateFromTools(t *testing.T) {
	turn := session.Turn{Cells: []session.Cell{
		{Kind: "tool", Tool: &session.ToolActivity{Name: "update_plan", Status: "succeeded"}},
		{Kind: session.ChecklistKind, Checklist: &tool.PlanState{Steps: []tool.PlanStep{{Step: "Verify", Status: "completed"}}}},
		{Kind: "tool", Tool: &session.ToolActivity{Name: "update_plan", Status: "failed", Error: "Invalid plan"}},
	}}
	cells := turnView(turn, nil).Cells
	if len(cells) != 2 || cells[0].Tool.Status != "succeeded" || cells[1].Tool.Error != "Invalid plan" {
		t.Fatalf("unexpected ACP transcript: %+v", cells)
	}
}
