package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agenttickrun"
	"clara/ent/cloud/run"
	"clara/internal/agent/prompts"
	"clara/internal/device"
	"clara/internal/logging"
	"clara/internal/relay"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
	"clara/pkg/tool"
)

const reportTickToolName = "report_tick"

type tickOrganizationReport struct {
	Summary           string
	NextAfter         time.Duration
	OnlyIfNewMessages bool
	CheckedFollowIDs  []string
}

type tickResidentResult struct {
	tickOrganizationReport
	Acted         bool
	effectStarted bool
}

// The caller holds the conversation lock.
func createTickResidentRun(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, key, alias, effort string) error {
	sequence, err := nextRunSequence(ctx, tx, chat)
	if err != nil {
		return err
	}
	return tx.Run.Create().SetID(key).SetConversationID(chat.ID).SetKind(run.KindClara).
		SetBackgroundTick(true).SetState(run.StateRunning).SetStartedAt(now()).
		SetSequence(sequence).SetModelAlias(alias).SetReasoningEffort(effort).Exec(ctx)
}

func (s *Service) finishTickResidentRun(ctx context.Context, tx *ent.Tx, claim *tickClaim, state run.State, reason string, at int64) error {
	update := tx.Run.Update().Where(run.IDEQ(claim.input.ID), run.BackgroundTickEQ(true), run.StateEQ(run.StateRunning)).
		SetState(state).SetFinishedAt(at).SetAcknowledged(true).ClearCheckpoint()
	if reason == device.DesktopOutcomeUnknown {
		update.SetAcknowledged(false).SetError(desktopUnknownStatus())
		s.DB.NotifyAccountActivityAfterCommit(tx, claim.input.AccountID)
	}
	return update.Exec(ctx)
}

func (s *Service) runTickResident(ctx context.Context, input tickResidentInput) (result tickResidentResult, err error) {
	ctx = relay.WithoutRequestBodyLogging(logging.WithRunID(ctx, input.ID))
	chat, err := s.Get(ctx, input.AccountID, input.ConversationID)
	if err != nil {
		return result, err
	}
	j := job{turn: input.ID, conversation: chat.ID, account: input.AccountID, title: chat.Title, kind: string(chat.Kind),
		cwd: chat.Cwd, modelAlias: input.ModelAlias, effort: input.ReasoningEffort, tick: &result}
	j.researchCleanup = newResearchTaskCleanup(ctx)
	defer func() { j.researchCleanup.finish(ctx, err) }()
	tools, cwd, err := s.prepareTools(ctx, &j)
	if err != nil {
		return result, err
	}
	tools = append(tools, reportTickTool(&result.tickOrganizationReport, input.Interval))
	state, err := readRunCheckpoint(ctx, s.DB.Client, j.conversation, nil)
	if err != nil {
		return result, err
	}
	state.discardLegacyPrompt()
	snapshot, zone, err := s.captureInputContext(ctx, j, cwd(), len(state.History), true)
	if err != nil {
		return result, err
	}
	state.PendingContext = append(state.PendingContext, snapshot)
	groups, err := s.effectiveToolGroups(ctx, j, residentRole)
	if err != nil {
		return result, err
	}
	// All heartbeat hints, including the optional report, describe script tools.
	var hints []tool.Tool
	if groups.Enabled("codemode") {
		hints = groups.Filter(tools)
	}
	instruction, err := renderTickPrompt(input, hints, zone)
	if err != nil {
		return result, err
	}
	memory, err := s.readMemoryChange(ctx, j, state)
	if err != nil {
		return result, err
	}
	if memory != nil {
		state.PendingMemory = append(state.PendingMemory, *memory)
	}
	header := messageHeader{id: input.ID, event: "tick", channel: "internal", createdAt: input.StartedAt}
	message := model.NewUserMessage(header.prependAt(instruction, zone))
	message.Metadata = &model.MessageMetadata{Kind: "user", TurnID: j.turn}
	state.appendPendingInputs(message)
	language, err := s.languageModel(ctx, j.account, j.modelAlias, j.effort)
	if err != nil {
		return result, err
	}
	if language == nil {
		return result, relay.ErrModel
	}
	ctx, committed := store.TrackCommittedChanges(ctx)
	err = s.streamModel(ctx, j, state, language, tools, cwd, residentRole)
	result.Acted = committed.Load()
	if err != nil {
		return result, err
	}
	if !state.Complete {
		return result, errors.New("The personal Agent did not finish its heartbeat.")
	}
	return result, ctx.Err()
}

func renderTickPrompt(input tickResidentInput, tools []tool.Tool, zone *time.Location) (string, error) {
	data := struct {
		Trigger, StartedAt, PreviousAt, PendingFollows                      string
		MessageSearch, WebSearch, WebFetch, MessageSend, FollowList, Report bool
	}{
		Trigger: "scheduled", StartedAt: time.UnixMilli(input.StartedAt).In(zone).Format(time.RFC3339),
		MessageSearch: promptToolDescription(tools, "message_search") != "",
		WebSearch:     promptToolDescription(tools, "web_search") != "",
		WebFetch:      promptToolDescription(tools, "web_fetch") != "",
		MessageSend:   promptToolDescription(tools, "message_send") != "",
		FollowList:    promptToolDescription(tools, "manage_tick_subscriptions") != "",
		Report:        promptToolDescription(tools, reportTickToolName) != "",
	}
	if input.Trigger == agenttickrun.TriggerSubscription {
		data.Trigger = "follow updated"
	}
	if input.BaselineAt > 0 {
		data.PreviousAt = time.UnixMilli(input.BaselineAt).In(zone).Format(time.RFC3339)
	}
	if len(input.PendingFollows) != 0 {
		data.PendingFollows = promptJSON(input.PendingFollows)
	}
	return prompts.Render("tick-heartbeat", data)
}

func reportTickTool(report *tickOrganizationReport, interval time.Duration) tool.Tool {
	return tool.Func(tool.Definition{Name: reportTickToolName,
		Description: "Optionally report completed heartbeat work. Provide a short summary for the run history, the IDs of follows you actually checked, or the delay in seconds before the next heartbeat. The delay cannot exceed the configured heartbeat interval.",
		Effects:     []tool.Effect{tool.EffectState},
	}, func(_ context.Context, input struct {
		Summary           *string  `json:"summary,omitempty"`
		NextAfterSeconds  *int64   `json:"next_after_seconds,omitempty"`
		OnlyIfNewMessages bool     `json:"only_if_new_messages,omitempty" description:"With next_after_seconds, skip this extra early check unless new personal chat input arrives. Never use for a deadline, follow, or external change."`
		CheckedFollowIDs  []string `json:"checked_follow_ids,omitempty" description:"IDs of follow targets you actually checked during this heartbeat."`
	}) (tool.Result, error) {
		if input.Summary != nil && len(*input.Summary) > 8192 {
			return tool.ErrorResult("Keep the heartbeat summary under 8192 bytes."), nil
		}
		if input.OnlyIfNewMessages && input.NextAfterSeconds == nil {
			return tool.ErrorResult("A conditional check requires next_after_seconds."), nil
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

func tickToolMayNeedRecovery(call model.ToolCall) bool {
	switch call.Name {
	case "pwd", "update_plan", reportTickToolName, faceExpressionToolName:
		return false
	case "manage_conversations", "manage_tick_subscriptions":
		var input struct{ Action string }
		if err := json.Unmarshal([]byte(call.Input), &input); err != nil {
			return false
		}
		switch input.Action {
		case "list", "list_projects", "get_project_instructions", "inspect", "queue", "report", "reviews":
			return false
		}
	}
	return true
}
