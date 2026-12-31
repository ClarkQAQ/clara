package chatapi

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"

	ent "clara/ent/cloud"
	"clara/ent/cloud/channeldelivery"
	"clara/ent/cloud/contextoperation"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/conversationplan"
	"clara/ent/cloud/conversationtitlejob"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/predicate"
	"clara/ent/cloud/questionwait"
	"clara/ent/cloud/run"
	v1 "clara/internal/rpc/cloud/v1"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/retry"
	"clara/internal/selected/cloud/cloud/endpoint"
	entsql "entgo.io/ent/dialect/sql"
)

type ChatAPI struct{ *endpoint.Context }

const TimelinePageSize = 50

func inConversationWorkspace(account string) predicate.Conversation {
	return conversation.And(conversation.AccountIDEQ(account), conversation.Temporary(false))
}

func listedConversations(ctx context.Context, client *ent.Client, account string) ([]*ent.Conversation, error) {
	return client.Conversation.Query().Where(inConversationWorkspace(account)).
		Order(ent.Desc(conversation.FieldPinned, conversation.FieldUpdatedAt), ent.Asc(conversation.FieldID)).All(ctx)
}

func (s ChatAPI) ReadTimeline(ctx context.Context, account string, req *v1.GetTimelineRequest, clara *ClaraTimeline) (*v1.GetTimelineResponse, error) {
	msg := &v1.GetTimelineResponse{}
	id := req.Id
	err := s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
		chat := tx.Conversation.Query().Where(conversation.AccountIDEQ(account), conversation.IDEQ(id))
		if clara != nil {
			chat.Where(conversation.KindEQ(conversation.KindClara))
		}
		selected, err := chat.Only(ctx)
		if err != nil {
			return err
		}
		msg.Title = selected.Title
		if !selected.Locked {
			msg.TitlePending, err = tx.ConversationTitleJob.Query().Where(
				conversationtitlejob.ConversationIDEQ(id), conversationtitlejob.TurnIDNotNil()).Exist(ctx)
			if err != nil {
				return err
			}
		}
		msg.PlanMode = selected.Kind == conversation.KindOrdinary && selected.PlanMode
		approved, pending, err := chats.ReadPlans(ctx, tx.Client(), selected)
		if err != nil {
			return err
		}
		msg.Plan, msg.PendingPlan = asConversationPlan(approved), asConversationPlan(pending)
		queue, err := chats.ReadQueue(ctx, tx, id)
		if err != nil {
			return err
		}
		msg.Queue = asQueue(queue)

		page := tx.Message.Query().Where(message.ConversationIDEQ(id), message.IDGT(req.After)).
			Order(ent.Desc(message.FieldID)).Limit(TimelinePageSize)
		if req.Before != 0 {
			page.Where(message.IDLT(req.Before))
		}
		rows, err := page.All(ctx)
		if err != nil {
			return err
		}
		slices.Reverse(rows)
		if err := chatlog.RestoreComposerContent(ctx, tx.Client(), rows); err != nil {
			return err
		}
		if clara != nil {
			if err := clara.LoadReactions(ctx, tx, id, rows); err != nil {
				return err
			}
		}
		if selected.Kind == conversation.KindOrdinary {
			if err := chatlog.RestoreInputGroups(ctx, tx, id, rows); err != nil {
				return err
			}
		}
		var messageTurns []string
		for _, row := range rows {
			if pending != nil && row.Key == pending.ID {
				row.PlanProposal = true
			}
			value := asMessage(row)
			msg.Messages = append(msg.Messages, value)
			if value.TurnId != "" {
				messageTurns = append(messageTurns, value.TurnId)
			}
		}
		if err := loadCallbackTargets(ctx, tx, account, msg.Messages); err != nil {
			return err
		}
		if err := loadDeliveryInterruptions(ctx, tx, msg.Messages); err != nil {
			return err
		}
		var preceding int64
		if len(rows) != 0 {
			preceding, err = tx.Message.Query().Where(message.ConversationIDEQ(id), message.IDLT(rows[0].ID)).
				Order(ent.Desc(message.FieldID)).FirstID(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			msg.HasOlder = preceding != 0
		}
		msg.Cursor, err = latestTimelineSequence(ctx, tx, event.ConversationIDEQ(id))
		if err != nil {
			return err
		}

		includeActive := req.Before == 0
		if includeActive && clara != nil {
			clara.HeartbeatRunning, err = tx.Run.Query().Where(run.ConversationIDEQ(id), run.BackgroundTickEQ(true),
				run.StateEQ(run.StateRunning)).Exist(ctx)
			if err != nil {
				return err
			}
		}
		var continueTurn string
		var continueSequence int64
		if includeActive {
			continueTurn, continueSequence, err = chats.ContinueTarget(ctx, tx, selected)
			if err != nil {
				return err
			}
			if continueTurn != "" {
				messageTurns = append(messageTurns, continueTurn)
			}
		}
		if selected.Kind == conversation.KindOrdinary {
			msg.BranchAfterMessageSequence = selected.BranchAfterMessageSequence
			msg.TimelineRevision, err = latestTimelineSequence(ctx, tx, event.ConversationIDEQ(id), event.KindEQ(chats.TimelineRegeneratedEvent))
			if err != nil {
				return err
			}
			if includeActive {
				if !selected.Locked && selected.SuggestionTurnID != "" {
					if selected.PromptSuggestion != "" {
						msg.PromptSuggestion = &v1.PromptSuggestion{TurnId: selected.SuggestionTurnID, Text: selected.PromptSuggestion}
					} else if s.Agents != nil && s.Agents.Suggestions.Pending(selected.SuggestionTurnID) {
						msg.PromptSuggestion = &v1.PromptSuggestion{TurnId: selected.SuggestionTurnID, Pending: true}
					}
				}
				retryTurn, retryMessage, edit, err := chats.RetryTarget(ctx, tx, selected)
				if err != nil {
					return err
				}
				if continueTurn == "" {
					msg.RetryTurnId, msg.RetryMessageId = retryTurn, retryMessage
				}
				if edit != nil {
					msg.EditableInput = &v1.EditableTurnInput{MessageId: edit.MessageID, Draft: edit.Draft, HasAttachments: edit.HasAttachments,
						TurnId: edit.TurnID, Correction: edit.Correction, ComposerContent: AsComposerContent(edit.ComposerContent)}
				}
				msg.PendingQuestions, err = pendingTimelineQuestions(ctx, tx, id)
				if err != nil {
					return err
				}
			}
		} else if selected.Kind == conversation.KindClara && msg.Cursor != 0 {
			// Clearing messages replaces the previous events with a marker at the start of the timeline.
			first, err := tx.Event.Query().Where(event.ConversationIDEQ(id)).
				Order(ent.Asc(event.FieldID)).Select(event.FieldKind).First(ctx)
			if err != nil {
				return err
			}
			if first.Kind == chats.TimelineClearedEvent {
				msg.TimelineRevision = first.ID
			}
		}
		msg.ContextOperations, err = timelineContextOperations(ctx, tx, id, rows, !msg.HasOlder && req.After == 0, includeActive)
		if err != nil {
			return err
		}
		turns, err := timelineRuns(ctx, tx, id, messageTurns, includeActive)
		if err != nil {
			return err
		}
		msg.Turns, msg.Process, err = timelineProcess(ctx, tx, id, turns)
		if err != nil {
			return err
		}
		for _, turn := range msg.Turns {
			if turn.Id == continueTurn {
				turn.ContinueSequence = continueSequence
			}
		}
		changes, err := timelineModelChanges(ctx, tx, id, rows, preceding)
		if err != nil {
			return err
		}
		if includeActive {
			operations, err := contextRetryEvents(ctx, tx, id, msg.ContextOperations)
			if err != nil {
				return err
			}
			changes = append(changes, operations...)
		}
		if len(changes) > 0 {
			msg.Process = append(msg.Process, changes...)
			slices.SortFunc(msg.Process, func(a, b *v1.Event) int { return cmp.Compare(a.Sequence, b.Sequence) })
		}
		if selected.Kind == conversation.KindOrdinary {
			for _, turn := range turns {
				messageTurns = append(messageTurns, turn.ID)
			}
			msg.TurnFiles, err = timelineTurnFiles(ctx, tx, selected, rows, messageTurns)
		}
		return err
	})
	return msg, err
}

func timelineModelChanges(ctx context.Context, tx *ent.Tx, id string, page []*ent.Message, preceding int64) ([]*v1.Event, error) {
	if len(page) == 0 {
		return nil, nil
	}
	// A divider belongs to the page containing the submitted message, even at a page boundary.
	rows, err := chats.SentModelChanges(ctx, tx, id, preceding, page[len(page)-1].ID)
	if err != nil {
		return nil, err
	}
	changes := make([]*v1.Event, 0, len(rows))
	for _, row := range rows {
		for page[0].ID <= row.AfterMessageSequence {
			page = page[1:]
		}
		input := page[0]
		if input.Role != "user" || input.SendKey != "" {
			continue
		}
		// An older picker event can precede a message sent after reverting the choice.
		change := AsEvent(row)
		current := asModelSelection(change.GetModelChange().GetCurrent())
		if current == nil || input.ModelSelection != nil && *current != chats.NormalizeSelection(*input.ModelSelection) {
			continue
		}
		changes = append(changes, change)
	}
	return changes, nil
}

func latestTimelineSequence(ctx context.Context, tx *ent.Tx, filters ...predicate.Event) (int64, error) {
	id, err := tx.Event.Query().Where(filters...).Order(ent.Desc(event.FieldID)).FirstID(ctx)
	return id, ent.MaskNotFound(err)
}

func loadCallbackTargets(ctx context.Context, tx *ent.Tx, account string, page []*v1.ChatMessage) error {
	visible := make(map[string]bool)
	for _, m := range page {
		if cb := m.Callback; cb != nil && cb.ConversationId != "" {
			visible[cb.ConversationId] = false
		}
	}
	if len(visible) > 0 {
		ids, err := tx.Conversation.Query().Where(conversation.AccountIDEQ(account),
			conversation.IDIn(slices.Collect(maps.Keys(visible))...)).IDs(ctx)
		if err != nil {
			return err
		}
		for _, id := range ids {
			visible[id] = true
		}
	}
	for _, m := range page {
		if cb := m.Callback; cb != nil {
			cb.TargetDeleted = !visible[cb.ConversationId]
		}
	}
	return nil
}

func loadDeliveryInterruptions(ctx context.Context, tx *ent.Tx, page []*v1.ChatMessage) error {
	anchors := make(map[string]*v1.ChatMessage)
	for _, m := range page {
		if m.Role == "assistant" && m.DeliveryState == "interrupted" && m.Id == m.SendKey {
			anchors[m.Id] = m
		}
	}
	if len(anchors) == 0 {
		return nil
	}
	rows, err := tx.ChannelDelivery.Query().Where(channeldelivery.MessageIDIn(slices.Collect(maps.Keys(anchors))...),
		channeldelivery.StateEQ("interrupted")).Select(channeldelivery.FieldID, channeldelivery.FieldMessageID,
		channeldelivery.FieldInterruption, channeldelivery.FieldProgress, channeldelivery.FieldFiles, channeldelivery.FieldBody).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		var files []json.RawMessage
		if err := json.Unmarshal(row.Files, &files); err != nil {
			return err
		}
		anchors[row.MessageID].Interruption = &v1.DeliveryInterruption{
			BatchId: row.ID, Revision: row.Interruption, BodySent: row.Body != "" && row.Progress > 0,
			FilesSent: max(0, row.Progress-1), FilesTotal: int64(len(files)),
		}
	}
	return nil
}

func pendingTimelineQuestions(ctx context.Context, tx *ent.Tx, id string) ([]*v1.Event, error) {
	waiting := questionwait.And(questionwait.ConversationIDEQ(id), questionwait.ResolvedAtEQ(0))
	rows, err := tx.Event.Query().Where(event.ConversationIDEQ(id), event.HasQuestionWaitsWith(waiting)).
		Order(ent.Asc(event.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	var result []*v1.Event
	result = endpoint.AppendMapped(result, rows, AsEvent)
	return result, nil
}

func timelineContextOperations(ctx context.Context, tx *ent.Tx, id string, page []*ent.Message, includeBeginning, includeActive bool) ([]*v1.ContextOperation, error) {
	var filters []predicate.ContextOperation
	if len(page) > 0 {
		filters = append(filters, contextoperation.And(contextoperation.AfterMessageSequenceGT(0),
			contextoperation.AfterMessageSequenceGTE(page[0].ID), contextoperation.AfterMessageSequenceLTE(page[len(page)-1].ID)))
	}
	if includeBeginning {
		filters = append(filters, contextoperation.AfterMessageSequenceEQ(0))
	}
	if includeActive {
		filters = append(filters, contextoperation.StateIn(contextoperation.StateRunning, contextoperation.StateStopping))
	}
	if len(filters) == 0 {
		return nil, nil
	}
	rows, err := tx.ContextOperation.Query().Where(contextoperation.ConversationIDEQ(id), contextoperation.Or(filters...)).
		Order(ent.Asc(contextoperation.FieldAfterMessageSequence, contextoperation.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	var result []*v1.ContextOperation
	for _, row := range rows {
		result = append(result, &v1.ContextOperation{
			Id: row.Key, Sequence: row.ID, Action: string(row.Action), State: string(row.State),
			TurnId: row.TurnID, AfterMessageSequence: row.AfterMessageSequence, StartedAt: row.StartedAt, FinishedAt: row.FinishedAt,
		})
	}
	return result, nil
}

func contextRetryEvents(ctx context.Context, tx *ent.Tx, conversation string, operations []*v1.ContextOperation) ([]*v1.Event, error) {
	var active []string
	for _, operation := range operations {
		if operation.State == string(contextoperation.StateRunning) {
			active = append(active, operation.Id)
		}
	}
	if len(active) == 0 {
		return nil, nil
	}
	rows, err := tx.Event.Query().Where(event.ConversationIDEQ(conversation), event.TurnIDIn(active...),
		event.KindIn(retry.ModelRetryEvent, retry.ModelRetryEndEvent)).All(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]*v1.Event, 0, len(rows))
	result = endpoint.AppendMapped(result, rows, AsEvent)
	return result, nil
}

func timelineRuns(ctx context.Context, tx *ent.Tx, id string, turnIDs []string, includeActive bool) ([]*ent.Run, error) {
	matching := run.And(run.BackgroundTickEQ(false), run.IDIn(turnIDs...))
	if includeActive {
		matching = run.Or(matching, run.And(run.BackgroundTickEQ(false), run.StateIn(run.StateQueued, run.StateRunning, run.StateStopping)),
			run.And(run.StateEQ(run.StateInterrupted), run.Acknowledged(false)))
	}
	rows, err := tx.Run.Query().Where(run.ConversationIDEQ(id), matching).
		Order(ent.Desc(run.FieldStartedAt, run.FieldSequence)).All(ctx)
	return slices.DeleteFunc(rows, func(row *ent.Run) bool {
		return row.BackgroundTick && !uncertainDeviceOutcome(row)
	}), err
}

func timelineProcess(ctx context.Context, tx *ent.Tx, id string, turns []*ent.Run) ([]*v1.Turn, []*v1.Event, error) {
	if len(turns) == 0 {
		return nil, nil, nil
	}
	turnIDs := make([]string, 0, len(turns))
	var active, running, planIDs []string
	for _, turn := range turns {
		turnIDs = append(turnIDs, turn.ID)
		if turn.PlanID != "" && turn.State == run.StateCompleted {
			planIDs = append(planIDs, turn.PlanID)
		}
		if turn.State == run.StateQueued || turn.State == run.StateRunning || turn.State == run.StateStopping {
			active = append(active, turn.ID)
		}
		if turn.State == run.StateRunning {
			running = append(running, turn.ID)
		}
	}
	var planDurations map[string]*int64
	if len(planIDs) != 0 {
		plans, err := tx.ConversationPlan.Query().Where(conversationplan.ConversationIDEQ(id),
			conversationplan.IDIn(planIDs...), conversationplan.StateEQ("completed")).
			Select(conversationplan.FieldTurnID, conversationplan.FieldDurationMs).All(ctx)
		if err != nil {
			return nil, nil, err
		}
		planDurations = make(map[string]*int64, len(plans))
		for _, plan := range plans {
			planDurations[plan.TurnID] = plan.DurationMs
		}
	}
	events := tx.Event.Query().Where(event.ConversationIDEQ(id), event.TurnIDIn(turnIDs...))
	type runStart struct {
		TurnID       string `json:"turn_id"`
		FirstAt      int64  `json:"min"`
		LastSequence int64  `json:"max"`
	}
	var transitions []runStart
	if err := events.Clone().Where(event.KindEQ("state"), event.BodyEQ("running")).GroupBy(event.FieldTurnID).
		Aggregate(ent.Min(event.FieldCreatedAt), ent.Max(event.FieldID)).Scan(ctx, &transitions); err != nil {
		return nil, nil, err
	}
	started := make(map[string]runStart, len(transitions))
	for _, row := range transitions {
		started[row.TurnID] = row
	}
	result := make([]*v1.Turn, 0, len(turns))
	for _, row := range turns {
		mode := v1.TurnMode_TURN_MODE_UNSPECIFIED
		if row.PlanMode != nil {
			mode = v1.TurnMode_TURN_MODE_EXECUTION
			if *row.PlanMode {
				mode = v1.TurnMode_TURN_MODE_PLAN
			}
		}
		failure, detail := endpoint.StoredError(row.Error)
		turn := &v1.Turn{Id: row.ID, State: string(row.State), Error: failure, ErrorDetail: detail, Mode: mode, RuntimeMode: row.RuntimeMode,
			PlanDurationMs:       planDurations[row.ID],
			RequiresConfirmation: row.State == run.StateInterrupted && !row.Acknowledged,
			StartedAt:            started[row.ID].FirstAt, FinishedAt: row.FinishedAt}
		if turn.RequiresConfirmation {
			turn.ConfirmationSequence = started[row.ID].LastSequence
		}
		result = append(result, turn)
	}
	kinds := event.KindIn("tool", "tool.call", "tool.output", "tool.result", "resume", "question", "question.async", "question.answered",
		"question.canceled", "step", "step.text", "progress", "task", "task.wait", "task.wait_end", "team", "runtime", "plan", "channel.interrupted", "channel.retry", "channel.confirmed",
		"model.start", "model.end", retry.ModelRetryEvent, retry.ModelRetryEndEvent, retry.ModelPartialEvent, "reasoning.summary", "reasoning.text")
	if turns[0].Kind == run.KindOrdinary {
		kinds = event.Or(kinds, event.KindIn("message", chats.UserStopEvent))
	}
	rows, err := events.Where(event.Or(kinds, event.And(event.KindEQ("reasoning.preview"), event.TurnIDIn(running...)),
		event.And(event.KindEQ("text.delta"), event.TurnIDIn(active...), afterProcessBoundary))).
		Order(ent.Asc(event.FieldID)).All(ctx)
	if err != nil {
		return nil, nil, err
	}
	if err := restoreSteeringKeys(ctx, tx, id, rows); err != nil {
		return nil, nil, err
	}
	var process []*v1.Event
	for _, row := range rows {
		// Continuing a turn reuses its ID and supersedes the previous stop.
		if row.Kind == chats.UserStopEvent && row.ID <= started[row.TurnID].LastSequence {
			continue
		}
		if row.Kind == "message" {
			if row.Body != "" {
				process = append(process, &v1.Event{Sequence: row.ID, TurnId: row.TurnID, Kind: "steer", Text: row.Body, CreatedAt: row.CreatedAt})
			}
			continue
		}
		process = append(process, AsEvent(row))
	}
	return result, process, nil
}

// Older message events omitted the send key. Match whole turns, since a page
// can start in the middle of a send. Published files also took an event slot.
func restoreSteeringKeys(ctx context.Context, tx *ent.Tx, id string, rows []*ent.Event) error {
	sends := make(map[string][]*ent.Event)
	for _, row := range rows {
		if row.Kind == "message" {
			sends[row.TurnID] = append(sends[row.TurnID], row)
		}
	}
	var turns []string
	for turn, events := range sends {
		if slices.ContainsFunc(events[1:], func(e *ent.Event) bool { return e.Body == "" }) {
			turns = append(turns, turn)
		}
	}
	if len(turns) == 0 {
		return nil
	}
	roots, err := tx.Message.Query().Where(message.ConversationIDEQ(id), message.TurnIDIn(turns...), message.SendKeyEQ(""),
		message.Or(message.RoleIn("user", "channel", "clara", "attachment"), message.And(message.RoleEQ("assistant"), message.AttachmentNotNil()))).
		Select(message.FieldKey, message.FieldTurnID, message.FieldRole).Order(ent.Asc(message.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	byTurn := make(map[string][]*ent.Message)
	for _, root := range roots {
		byTurn[root.TurnID] = append(byTurn[root.TurnID], root)
	}
	for turn, batch := range byTurn {
		events := sends[turn]
		if !slices.EqualFunc(events, batch, func(e *ent.Event, root *ent.Message) bool {
			return e.Body == "" || e.Body == root.Key
		}) {
			continue
		}
		for i, root := range batch {
			if i > 0 && root.Role != "assistant" && root.Role != "attachment" {
				events[i].Body = root.Key
			}
		}
	}
	return nil
}

func afterProcessBoundary(s *entsql.Selector) {
	boundary := entsql.Dialect(s.Dialect()).Table(event.Table).As("boundary")
	s.Where(entsql.NotExists(s.New().Select(boundary.C(event.FieldID)).From(boundary).Where(entsql.And(
		entsql.ColumnsEQ(boundary.C(event.FieldConversationID), s.C(event.FieldConversationID)),
		entsql.ColumnsEQ(boundary.C(event.FieldTurnID), s.C(event.FieldTurnID)),
		entsql.ColumnsGT(boundary.C(event.FieldID), s.C(event.FieldID)),
		entsql.Or(entsql.In(boundary.C(event.FieldKind), "progress", "resume", "model.start"),
			entsql.And(entsql.EQ(boundary.C(event.FieldKind), "step"), entsql.NEQ(boundary.C(event.FieldBody), "final"))),
	))))
}
