package tick

import (
	"context"
	"errors"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agenttickrun"
	"clara/ent/cloud/run"
	"clara/internal/logging"
	"clara/internal/selected/chat/agent/subagent/lifecycle"
	"clara/internal/selected/chat/cloud/checkpoint"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/chat/cloud/prompts"
	"clara/internal/selected/chat/cloud/roles"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/devices/cloud"
	"clara/internal/selected/models/cloud"
	ticktools "clara/internal/selected/personal-agent/agent"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
	"clara/pkg/tool"
)

// The caller holds the conversation lock.
func createTickResidentRun(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, key, alias, effort string) error {
	sequence, err := runevents.NextRunSequence(ctx, tx, chat)
	if err != nil {
		return err
	}
	return tx.Run.Create().SetID(key).SetConversationID(chat.ID).SetKind(run.KindClara).
		SetBackgroundTick(true).SetState(run.StateRunning).SetStartedAt(host.Now()).
		SetSequence(sequence).SetModelAlias(alias).SetReasoningEffort(effort).Exec(ctx)
}

func (s *Service) finishTickResidentRun(ctx context.Context, tx *ent.Tx, claim *TickClaim, state run.State, reason string, at int64) error {
	update := tx.Run.Update().Where(run.IDEQ(claim.Input.ID), run.BackgroundTickEQ(true), run.StateEQ(run.StateRunning)).
		SetState(state).SetFinishedAt(at).SetAcknowledged(true).ClearCheckpoint()
	if reason == device.DesktopOutcomeUnknown {
		update.SetAcknowledged(false).SetError(checkpoint.DesktopUnknownStatus())
		s.DB.NotifyAccountActivityAfterCommit(tx, claim.Input.AccountID)
	}
	return update.Exec(ctx)
}

func (s *Service) RunTickResident(ctx context.Context, input TickResidentInput) (result turnstate.TickResidentResult, err error) {
	ctx = relay.WithoutRequestBodyLogging(logging.WithRunID(ctx, input.ID))
	chat, err := runevents.OwnedConversation(ctx, s.DB.Client, input.AccountID, input.ConversationID)
	if err != nil {
		return result, err
	}
	j := turnstate.Job{
		Identity:   turnstate.Identity{Turn: input.ID, Conversation: chat.ID, Account: input.AccountID, Kind: string(chat.Kind)},
		Title:      chat.Title,
		Cwd:        chat.Cwd,
		ModelAlias: input.ModelAlias,
		Effort:     input.ReasoningEffort,
		Resources:  turnstate.Resources{Tick: &result},
	}
	j.ResearchCleanup = lifecycle.NewResearchTaskCleanup(ctx)
	defer func() { j.ResearchCleanup.Finish(ctx, err) }()
	tools, cwd, err := s.Tools.PrepareTools(ctx, &j)
	if err != nil {
		return result, err
	}
	tools = append(tools, ticktools.ReportTickTool(&result.TickOrganizationReport, input.Interval))
	state, err := checkpoint.ReadRunCheckpoint(ctx, s.DB.Client, j.Conversation, nil)
	if err != nil {
		return result, err
	}
	state.DiscardLegacyPrompt()
	snapshot, zone, err := s.Prompting.CaptureInputContext(ctx, j, cwd(), len(state.History), true)
	if err != nil {
		return result, err
	}
	state.PendingContext = append(state.PendingContext, snapshot)
	instruction, err := RenderTickPrompt(input, tools, zone)
	if err != nil {
		return result, err
	}
	memory, err := s.Prompting.ReadMemoryChange(ctx, j, state)
	if err != nil {
		return result, err
	}
	if memory != nil {
		state.PendingMemory = append(state.PendingMemory, *memory)
	}
	header := chatlog.MessageHeader{ID: input.ID, Event: "tick", Channel: "internal", CreatedAt: input.StartedAt}
	message := model.NewUserMessage(header.PrependAt(instruction, zone))
	message.Metadata = &model.MessageMetadata{Kind: "user", TurnID: j.Turn}
	state.AppendPendingInputs(message)
	language, err := s.LanguageModel(ctx, j.Account, j.ModelAlias, j.Effort)
	if err != nil {
		return result, err
	}
	if language == nil {
		return result, relay.ErrModel
	}
	ctx, committed := store.TrackCommittedChanges(ctx)
	err = s.Execution.StreamModel(ctx, j, state, language, tools, cwd, roles.ResidentRole)
	result.Acted = committed.Load()
	if err != nil {
		return result, err
	}
	if !state.Complete {
		//nolint:staticcheck // ST1005 would change the existing heartbeat failure message.
		return result, errors.New("The personal Agent did not finish its heartbeat.")
	}
	return result, ctx.Err()
}

func RenderTickPrompt(input TickResidentInput, tools []tool.Tool, zone *time.Location) (string, error) {
	data := struct {
		Trigger, StartedAt, PreviousAt, PendingFollows                      string
		MessageSearch, WebSearch, WebFetch, MessageSend, FollowList, Report bool
	}{
		Trigger: "scheduled", StartedAt: time.UnixMilli(input.StartedAt).In(zone).Format(time.RFC3339),
		MessageSearch: prompting.PromptToolDescription(tools, "clara__context__list") != "",
		WebSearch:     prompting.PromptToolDescription(tools, "clara__web__search") != "",
		WebFetch:      prompting.PromptToolDescription(tools, "clara__web__fetch") != "",
		MessageSend:   prompting.PromptToolDescription(tools, "clara__message__send") != "",
		FollowList:    prompting.PromptToolDescription(tools, "clara__tick__manage_subscriptions") != "",
		Report:        prompting.PromptToolDescription(tools, ticktools.ReportTickToolName) != "",
	}
	if input.Trigger == agenttickrun.TriggerSubscription {
		data.Trigger = "follow updated"
	}
	if input.BaselineAt > 0 {
		data.PreviousAt = time.UnixMilli(input.BaselineAt).In(zone).Format(time.RFC3339)
	}
	if len(input.PendingFollows) != 0 {
		data.PendingFollows = host.PromptJSON(input.PendingFollows)
	}
	return prompts.Render("tick-heartbeat", data)
}
