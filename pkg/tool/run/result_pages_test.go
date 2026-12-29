package run

import (
	"strings"
	"testing"

	"clara/pkg/model"
)

func TestPersistentVerificationIncludesEarlyEvidenceAndEntireProposal(t *testing.T) {
	long := strings.Repeat("x", 70<<10)
	r := Runtime{State: &State{Reports: "early report" + long}}
	history := []model.Message{model.NewUserMessage(long + "goal end"),
		{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolName: "read", Input: long + "input end"}}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{Output: model.ToolResultOutputContentText{Text: long + "output end"}}}}}
	brief := r.reviewBrief(history, long+"criteria end", long+"proposal end")
	for _, want := range []string{"goal end", "input end", "output end", "early report", "criteria end", "proposal end"} {
		if !strings.Contains(brief, want) {
			t.Fatalf("verification lost %q", want)
		}
	}
}
