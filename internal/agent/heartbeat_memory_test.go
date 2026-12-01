package agent

import (
	"testing"
	"time"

	"clara-code/pkg/model"
)

func TestHeartbeatMemoryRequiresExplicitChange(t *testing.T) {
	var run tickResidentResult
	report := reportTickTool(&run.tickOrganizationReport, 2*time.Hour)
	memory := updateHeartbeatMemoryTool(&run)
	if _, ok := report.Info().Parameters["memory"]; ok {
		t.Fatal("report_tick still exposes a memory update")
	}
	legacy, err := report.Run(t.Context(), model.ToolCall{Input: `{"memory":"Routine checks: no changes."}`})
	if err != nil || !legacy.IsError || run.Memory != nil {
		t.Fatalf("report_tick accepted a legacy memory argument: %+v, %v", legacy, err)
	}
	quiet, err := report.Run(t.Context(), model.ToolCall{Input: `{"summary":"Routine checks: no changes.","next_after_seconds":90,"checked_follow_ids":["follow-1"]}`})
	if err != nil || quiet.IsError || run.Memory != nil || run.Summary != "Routine checks: no changes." ||
		run.NextAfter != 90*time.Second || len(run.CheckedFollowIDs) != 1 || run.CheckedFollowIDs[0] != "follow-1" {
		t.Fatalf("heartbeat summary did not remain separate from memory: %+v, %v", run, err)
	}

	for _, args := range []string{`{"memory":"Retained preference."}`, `{"reason":"Clear memory."}`, `{"memory":"Retained preference.","reason":"  "}`} {
		invalid, err := memory.Run(t.Context(), model.ToolCall{Input: args})
		if err != nil || !invalid.IsError || run.Memory != nil {
			t.Fatalf("heartbeat memory accepted incomplete input %s: %+v, %v", args, invalid, err)
		}
	}
	update, err := memory.Run(t.Context(), model.ToolCall{Input: `{"memory":"  Prefer a short greeting.\r\nUse Chinese.\r  ","reason":"  Learned a reply preference.  "}`})
	if err != nil || update.IsError || run.Memory == nil || *run.Memory != "Prefer a short greeting.\nUse Chinese." || run.MemoryReason != "Learned a reply preference." {
		t.Fatalf("heartbeat memory was not normalized and staged: %+v, %v", run, err)
	}
	clear, err := memory.Run(t.Context(), model.ToolCall{Input: `{"memory":"","reason":"Remove outdated preferences."}`})
	if err != nil || clear.IsError || run.Memory == nil || *run.Memory != "" || run.MemoryReason != "Remove outdated preferences." {
		t.Fatalf("heartbeat memory did not stage explicit clearing: %+v, %v", run, err)
	}
}
