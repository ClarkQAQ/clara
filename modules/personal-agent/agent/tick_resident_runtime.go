package tick

import (
	"context"
	"slices"
	"strings"
	"time"

	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/tool"
)

const ReportTickToolName = "clara__tick__report"

func ReportTickTool(report *turnstate.TickOrganizationReport, interval time.Duration) tool.Tool {
	return tool.Func(tool.Definition{Name: ReportTickToolName, OutputSchema: tool.TextSchema(),
		Description: "Optionally report completed heartbeat work. Provide a short summary for the run history, the IDs of follows you actually checked, or the delay in seconds before the next heartbeat. The delay cannot exceed the configured heartbeat interval.",
		Effects:     []tool.Effect{tool.EffectState},
	}, func(_ context.Context, input struct {
		Summary           *string  `json:"summary,omitempty" description:"At most 8192 bytes."`
		NextAfterSeconds  *int64   `json:"next_after_seconds,omitempty" minimum:"1"`
		OnlyIfNewMessages bool     `json:"only_if_new_messages,omitempty" description:"With next_after_seconds, skip this extra early check unless new personal chat input arrives. Never use for a deadline, follow, or external change."`
		CheckedFollowIDs  []string `json:"checked_follow_ids,omitempty" description:"IDs of follow targets you actually checked during this heartbeat."`
	}) (tool.Result, error) {
		if input.Summary != nil && len(*input.Summary) > 8192 {
			return tool.ErrorResult("Keep the heartbeat summary at or below 8192 bytes."), nil
		}
		if input.OnlyIfNewMessages && input.NextAfterSeconds == nil {
			return tool.ErrorResult("only_if_new_messages requires next_after_seconds."), nil
		}
		if input.NextAfterSeconds != nil && (*input.NextAfterSeconds <= 0 || *input.NextAfterSeconds > int64(interval/time.Second)) {
			return tool.ErrorResult("The requested delay must be positive and within the configured heartbeat interval."), nil
		}
		if input.Summary != nil {
			report.Summary = strings.TrimSpace(*input.Summary)
		}
		if input.NextAfterSeconds != nil {
			report.NextAfter = time.Duration(*input.NextAfterSeconds) * time.Second
			report.OnlyIfNewMessages = input.OnlyIfNewMessages
		}
		for _, id := range input.CheckedFollowIDs {
			id = strings.TrimSpace(id)
			if id != "" && !slices.Contains(report.CheckedFollowIDs, id) {
				report.CheckedFollowIDs = append(report.CheckedFollowIDs, id)
			}
		}
		return tool.TextResult("Recorded for heartbeat completion."), nil
	})
}
