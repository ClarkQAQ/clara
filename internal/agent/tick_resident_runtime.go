package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/agenttickrun"
	"clara-cloud/ent/run"
	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/logging"
	"clara-cloud/internal/relay"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
)

const reportTickToolName = "report_tick"

type tickOrganizationReport struct {
	Summary          string
	Memory           *string
	NextAfter        time.Duration
	CheckedFollowIDs []string
}

type tickResidentResult struct {
	tickOrganizationReport
	Acted bool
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

func finishTickResidentRun(ctx context.Context, tx *ent.Tx, key string, state run.State, at int64) error {
	return tx.Run.Update().Where(run.IDEQ(key), run.BackgroundTickEQ(true), run.StateEQ(run.StateRunning)).
		SetState(state).SetFinishedAt(at).SetAcknowledged(true).ClearCheckpoint().Exec(ctx)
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
	tools, cwd := s.assembleTools(j)
	tools = append(tools, reportTickTool(&result.tickOrganizationReport, input.Interval))
	instruction, err := renderTickPrompt(input, tools)
	if err != nil {
		return result, err
	}
	state, err := readRunCheckpoint(ctx, s.DB.Client, j.conversation, nil)
	if err != nil {
		return result, err
	}
	state.discardLegacyPrompt()
	memory, err := s.readMemoryChange(ctx, j, state)
	if err != nil {
		return result, err
	}
	if memory != nil {
		state.PendingMemory = append(state.PendingMemory, *memory)
	}
	header := messageHeader{id: input.ID, event: "tick", channel: "internal", createdAt: input.StartedAt}
	message := model.NewUserMessage(header.prepend(instruction))
	message.Metadata = &model.MessageMetadata{Kind: "user", TurnID: j.turn}
	state.History = append(state.History, message)
	language, err := s.languageModel(ctx, j.account, j.modelAlias, j.effort)
	if err != nil {
		return result, err
	}
	if language == nil {
		return result, relay.ErrModel
	}
	if err := s.streamModel(ctx, j, state, language, tools, cwd, residentRole); err != nil {
		return result, err
	}
	if !state.Complete {
		return result, errors.New("The personal Agent did not finish its heartbeat.")
	}
	return result, ctx.Err()
}

func renderTickPrompt(input tickResidentInput, tools []tool.Tool) (string, error) {
	data := struct {
		Trigger, StartedAt, PreviousAt, PendingFollows              string
		MessageSearch, WebSearch, WebFetch, MessageSend, FollowList bool
	}{
		Trigger: "scheduled", StartedAt: time.UnixMilli(input.StartedAt).UTC().Format(time.RFC3339),
		MessageSearch: promptToolDescription(tools, "message_search") != "",
		WebSearch:     promptToolDescription(tools, "web_search") != "",
		WebFetch:      promptToolDescription(tools, "web_fetch") != "",
		MessageSend:   promptToolDescription(tools, "message_send") != "",
		FollowList:    promptToolDescription(tools, "manage_tick_subscriptions") != "",
	}
	if input.Trigger == agenttickrun.TriggerSubscription {
		data.Trigger = "follow updated"
	}
	if input.BaselineAt > 0 {
		data.PreviousAt = time.UnixMilli(input.BaselineAt).UTC().Format(time.RFC3339)
	}
	if len(input.PendingFollows) != 0 {
		data.PendingFollows = promptJSON(input.PendingFollows)
	}
	return prompts.Render("tick-heartbeat", data)
}

func reportTickTool(report *tickOrganizationReport, interval time.Duration) tool.Tool {
	return tool.Func(tool.Definition{Name: reportTickToolName,
		Description: "Optionally report completed heartbeat work. Provide a short summary for the run history, a complete updated heartbeat memory for future personal Agent chats, the IDs of follows you actually checked, or the delay in seconds before the next heartbeat. Omit memory to keep existing heartbeat memory or send an empty string to clear it. The delay cannot exceed the configured heartbeat interval.",
		Effects:     []tool.Effect{tool.EffectState},
	}, func(_ context.Context, input struct {
		Summary          *string  `json:"summary,omitempty"`
		Memory           *string  `json:"memory,omitempty"`
		NextAfterSeconds *int64   `json:"next_after_seconds,omitempty"`
		CheckedFollowIDs []string `json:"checked_follow_ids,omitempty" description:"IDs of follow targets you actually checked during this heartbeat."`
	}) (tool.Result, error) {
		if input.Summary != nil && len(*input.Summary) > 8192 {
			return tool.ErrorResult("Keep the heartbeat summary under 8192 bytes."), nil
		}
		if input.Memory != nil && len(*input.Memory) > 64<<10 {
			return tool.ErrorResult("Keep the heartbeat memory under 64 KiB."), nil
		}
		if input.NextAfterSeconds != nil && (*input.NextAfterSeconds <= 0 || *input.NextAfterSeconds > int64(interval/time.Second)) {
			return tool.ErrorResult("The requested delay must be positive and within the configured heartbeat interval."), nil
		}
		if input.Summary != nil {
			report.Summary = strings.TrimSpace(*input.Summary)
		}
		if input.Memory != nil {
			memory := strings.TrimSpace(*input.Memory)
			report.Memory = &memory
		}
		if input.NextAfterSeconds != nil {
			report.NextAfter = time.Duration(*input.NextAfterSeconds) * time.Second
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

func tickToolHasPersistentEffect(call model.ToolCall) bool {
	switch call.Name {
	case "pwd", "update_plan", reportTickToolName:
		return false
	case "manage_conversations", "manage_tick_subscriptions":
		var input struct{ Action string }
		if err := json.Unmarshal([]byte(call.Input), &input); err != nil {
			return false
		}
		switch input.Action {
		case "list", "list_projects", "get_project_instructions", "inspect", "queue":
			return false
		}
	}
	return true
}
