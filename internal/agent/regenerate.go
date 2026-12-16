package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"clara/internal/apperror"
	"clara/internal/db/ent"
	"clara/internal/db/ent/contextoperation"
	"clara/internal/db/ent/conversationplan"
	"clara/internal/db/ent/conversationtitlejob"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/run"
	"clara/internal/db/ent/submission"
	"clara/internal/db/ent/turninput"
	"clara/internal/db/entstore"
	"clara/internal/id"
	"clara/internal/relay"
	"clara/pkg/model"
	entsql "entgo.io/ent/dialect/sql"
)

const TimelineRegeneratedEvent = "timeline.regenerated"

var ErrStaleRetry = apperror.New("retry_stale", "Only the latest reply can be regenerated")

type retryTarget struct {
	run   *ent.Run
	reply *ent.Message
	input []*ent.Message

	// The original input was still queued when the run stopped.
	neverReceived bool
}

func (t retryTarget) IDs() (turn, reply string) {
	if t.run != nil {
		turn = t.run.ID
	}
	if t.reply != nil {
		reply = t.reply.Key
	}
	return turn, reply
}

// RetryTarget returns the current regeneration and editing targets.
func RetryTarget(ctx context.Context, tx *ent.Tx, conversation *ent.Conversation) (turnID, messageID string, edit *EditableTurnInput, err error) {
	if conversation.Kind != "ordinary" || conversation.Archived || conversation.Locked || conversation.Paused {
		return "", "", nil, nil
	}
	editable, err := latestEditableInput(ctx, tx.Client(), conversation)
	if err != nil {
		return "", "", nil, err
	}
	if editable != nil {
		correction, err := hasRecoveryBoundary(ctx, tx.Client(), editable.run)
		if err != nil {
			return "", "", nil, err
		}
		edit = &EditableTurnInput{TurnID: editable.run.ID, MessageID: editable.input[0].Key, Draft: editable.draft,
			HasAttachments: len(editable.files) != 0, Correction: correction || editable.run.State == run.StateInterrupted}
		edit.ComposerContent = editable.input[0].ComposerContent
		if edit.ComposerContent == nil && editable.receipt != nil {
			edit.ComposerContent, err = submissionContent(editable.receipt)
			if err != nil {
				return "", "", nil, err
			}
		}
	}
	if err := ensureIdle(ctx, tx, conversation.ID); err != nil {
		if errors.Is(err, ErrBusy) {
			return "", "", edit, nil
		}
		return "", "", nil, err
	}
	blocked, err := hasUnconfirmedRun(ctx, tx.Client(), conversation.ID)
	if err != nil || blocked {
		return "", "", edit, err
	}
	target, err := latestRetryTarget(ctx, tx.Client(), conversation)
	if err != nil || len(target.input) == 0 {
		return "", "", edit, err
	}
	turnID, messageID = target.IDs()
	return turnID, messageID, edit, nil
}

func latestRetryTarget(ctx context.Context, client *ent.Client, conversation *ent.Conversation) (retryTarget, error) {
	current, err := latestOrdinaryRecoveryRun(ctx, client, conversation.ID)
	if err == nil {
		if current.PlanID != "" {
			return retryTarget{}, nil
		}
		switch current.State {
		case run.StateFailed, run.StateStopped:
			boundary, err := hasRecoveryBoundary(ctx, client, current)
			if err != nil || boundary {
				return retryTarget{}, err
			}
		case run.StateCompleted:
		default:
			return retryTarget{}, nil
		}
		target, err := retryRunTarget(ctx, client, current)
		if err != nil || len(target.input) == 0 {
			return retryTarget{}, err
		}
		later, err := laterRecoveryMessages(ctx, client, current, target.input)
		if err != nil || later {
			return retryTarget{}, err
		}
		return target, nil
	}
	if !ent.IsNotFound(err) {
		return retryTarget{}, err
	}
	if conversation.BranchAfterMessageSequence == 0 {
		return retryTarget{}, nil
	}
	reply, err := client.Message.Query().Where(message.ConversationIDEQ(conversation.ID), conversationalMessage()).
		Order(ent.Desc(message.FieldID)).First(ctx)
	if ent.IsNotFound(err) {
		return retryTarget{}, nil
	}
	if err != nil {
		return retryTarget{}, err
	}
	if reply.TurnID != "" || reply.Role != "assistant" || reply.ID > conversation.BranchAfterMessageSequence {
		return retryTarget{}, nil
	}
	queued, err := client.Submission.Query().Where(queuedSubmissions(conversation.ID)...).Exist(ctx)
	if err != nil || queued {
		return retryTarget{}, err
	}
	later, err := client.Message.Query().Where(message.ConversationIDEQ(conversation.ID), message.IDGT(conversation.BranchAfterMessageSequence),
		message.SendKeyEQ(""), message.RoleIn("user", "channel", "clara", "assistant", "callback", "attachment")).Exist(ctx)
	if err != nil || later {
		return retryTarget{}, err
	}
	boundary, err := inheritedInputBoundary(ctx, client, reply)
	if err != nil {
		return retryTarget{}, err
	}
	inputs, err := client.Message.Query().Where(message.ConversationIDEQ(conversation.ID), message.TurnIDEQ(""),
		message.IDGT(boundary), message.IDLT(reply.ID), message.RoleIn("user", "channel", "clara"), message.SendKeyEQ("")).
		Order(ent.Asc(message.FieldID)).All(ctx)
	return retryTarget{reply: reply, input: inputs}, err
}

func retryRunTarget(ctx context.Context, client *ent.Client, current *ent.Run) (retryTarget, error) {
	rows, err := client.Message.Query().Where(message.ConversationIDEQ(current.ConversationID), message.TurnIDEQ(current.ID),
		message.SendKeyEQ(""), message.RoleIn("user", "channel", "clara")).
		WithTurnInputs(func(q *ent.TurnInputQuery) { q.Where(turninput.TurnIDEQ(current.ID)) }).
		Order(ent.Asc(message.FieldID)).All(ctx)
	if err != nil {
		return retryTarget{}, err
	}
	target := retryTarget{run: current}
	var delivered, queued []*ent.Message
	for _, row := range rows {
		if len(row.Edges.TurnInputs) > 0 && row.Edges.TurnInputs[0].Delivered {
			delivered = append(delivered, row)
			continue
		}
		item, err := client.Submission.Query().Where(submission.KeyEQ(row.Key),
			submission.Or(submission.StatusIn(submission.StatusQueued, submission.StatusDelivered),
				submission.And(submission.StatusEQ(submission.StatusSteering), submission.TurnIDEQ(current.ID)))).Only(ctx)
		if ent.IsNotFound(err) {
			if len(row.Edges.TurnInputs) > 0 {
				queued = append(queued, row)
			}
			continue
		}
		if err != nil {
			return retryTarget{}, err
		}
		if len(row.Edges.TurnInputs) == 0 && item.Status == submission.StatusDelivered {
			delivered = append(delivered, row)
		} else {
			queued = append(queued, row)
		}
	}
	target.input = delivered
	if len(delivered) == 0 {
		target.input, target.neverReceived = queued, len(queued) > 0
	}
	return target, nil
}

func laterRecoveryMessages(ctx context.Context, client *ent.Client, current *ent.Run, input []*ent.Message) (bool, error) {
	if len(input) > 1 {
		return true, nil
	}
	queue := client.Submission.Query().Where(submission.ConversationIDEQ(current.ConversationID),
		submission.StatusIn(submission.StatusQueued, submission.StatusPendingEdit))
	later := client.Message.Query().Where(message.ConversationIDEQ(current.ConversationID), message.SendKeyEQ(""),
		message.Or(message.RoleIn("user", "channel", "clara", "callback"),
			message.And(message.RoleIn("assistant", "attachment"), message.TurnIDNEQ(current.ID))))
	if len(input) == 1 {
		queue.Where(submission.KeyNEQ(input[0].Key))
		later.Where(message.IDGT(input[0].ID))
	} else {
		later.Where(message.CreatedAtGT(current.StartedAt))
	}
	queued, err := queue.Exist(ctx)
	if err != nil || queued {
		return queued, err
	}
	return later.Exist(ctx)
}

func conversationalMessage() predicate.Message {
	return message.And(message.SendKeyEQ(""), message.Or(message.RoleIn("user", "clara", "channel"),
		message.And(message.RoleEQ("assistant"), message.AttachmentIsNil())))
}

func inheritedInputBoundary(ctx context.Context, client *ent.Client, reply *ent.Message) (int64, error) {
	sequence, err := client.Message.Query().Where(message.ConversationIDEQ(reply.ConversationID), message.IDLT(reply.ID),
		message.Or(message.And(message.RoleEQ("assistant"), message.AttachmentIsNil()), message.TurnIDNEQ(""))).
		Order(ent.Desc(message.FieldID)).FirstID(ctx)
	if ent.IsNotFound(err) {
		return 0, nil
	}
	return sequence, err
}

func (s *Service) Regenerate(ctx context.Context, account, conversation, turnID, messageID string, selection *ModelSelection, edit *TurnInputEdit) (string, error) {
	if (turnID == "") == (messageID == "") {
		return "", ErrInvalid
	}
	if edit != nil {
		if turnID == "" {
			return "", ErrInvalid
		}
		return s.editLatestTurn(ctx, account, conversation, turnID, selection, *edit)
	}
	var replacement string
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		c, err := mutableConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if c.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if c.Archived {
			return ErrArchived
		}
		if c.Paused {
			return ErrBusy
		}
		if c.GroupID != "" {
			if _, err := readProject(ctx, tx.Client(), account, c.GroupID); err != nil {
				return err
			}
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		if err := s.canSubmit(ctx, tx, c); err != nil {
			return err
		}
		target, err := latestRetryTarget(ctx, tx.Client(), c)
		if err != nil {
			return err
		}
		targetTurn, targetReply := target.IDs()
		if len(target.input) == 0 || turnID != targetTurn || messageID != targetReply {
			return ErrStaleRetry
		}
		if limit := s.Limits().QuotaConcurrentTurns; limit > 0 {
			active, err := activeRunCount(ctx, tx.Client(), account)
			if err != nil {
				return err
			}
			if active >= limit {
				return ErrBusy
			}
		}
		model, err := s.retryModel(ctx, tx, c, selection)
		if err != nil {
			return err
		}
		replacement, err = s.replaceReply(ctx, tx, c, target, model, c.PlanMode)
		return err
	})
	if err != nil {
		return "", err
	}
	s.signal()
	return replacement, nil
}

func (s *Service) retryModel(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, selection *ModelSelection) (ModelSelection, error) {
	choice := ModelSelection{Alias: chat.ModelAlias, Effort: chat.ReasoningEffort, RuntimeMode: chat.RuntimeMode}
	if selection != nil {
		choice = *selection
		if !validRuntime(choice.RuntimeMode, false) {
			return choice, ErrInvalid
		}
	}
	if s.SelectModel == nil {
		return choice, nil
	}
	alias, err := s.SelectModel(ctx, tx, chat.AccountID, choice.Alias, choice.Effort)
	if selection == nil && choice.Effort != "" && errors.Is(err, relay.ErrModel) {
		alias, err = s.SelectModel(ctx, tx, chat.AccountID, chat.ModelAlias, "")
		choice.Effort = ""
	}
	choice.Alias = alias
	return choice, err
}

func (s *Service) replaceReply(ctx context.Context, tx *ent.Tx, chat *ent.Conversation, target retryTarget, selection ModelSelection, plan bool) (string, error) {
	conversation := chat.ID
	source, err := retryHistory(ctx, tx, chat, target)
	if err != nil {
		return "", err
	}
	if err := installAgentHistory(ctx, tx, conversation, source.version, source.history, source.window); err != nil {
		return "", err
	}
	// Keep the old run in the ordinal calculation, even when it will be removed.
	replacement := id.New("turn")
	selected := *chat
	selected.RuntimeMode = selection.RuntimeMode
	if _, err := createQueuedRun(ctx, tx, &selected, replacement, selection.Alias, selection.Effort, plan); err != nil {
		return "", err
	}
	if err := discardRetryOutput(ctx, tx, conversation, target); err != nil {
		return "", err
	}
	for _, input := range target.input {
		if err := tx.Message.Update().Where(message.ConversationIDEQ(conversation), messageBatchRows(input.Key)).
			SetTurnID(replacement).Exec(ctx); err != nil {
			return "", err
		}
		if err := addRunInput(ctx, tx, input, replacement, false); err != nil {
			return "", err
		}
		if err := tx.Submission.Update().Where(submission.KeyEQ(input.Key)).SetTurnID(replacement).SetKnowledgeEdit(false).
			SetStatus(submission.StatusSteering).Exec(ctx); err != nil {
			return "", err
		}
	}
	if err := queueChanged(ctx, s.DB, tx, conversation); err != nil {
		return "", err
	}
	return replacement, insertEvent(ctx, s.DB, tx, conversation, "", TimelineRegeneratedEvent, "")
}

func retryHistory(ctx context.Context, tx *ent.Tx, conversation *ent.Conversation, target retryTarget) (historySource, error) {
	source, err := readHistory(ctx, tx, conversation.ID)
	if err != nil || target.neverReceived {
		return source, err
	}
	cut := func(prefix []model.Message) (historySource, error) {
		window, err := source.window.Cut(source.history, prefix)
		return historySource{version: source.version, history: prefix, window: window}, err
	}
	if target.run != nil && len(target.run.Checkpoint) != 0 {
		var saved checkpoint
		if err := json.Unmarshal(target.run.Checkpoint, &saved); err != nil {
			return source, err
		}
		for i, message := range saved.History {
			if message.Metadata != nil && message.Metadata.Kind == "user" && message.Metadata.TurnID == target.run.ID {
				return cut(removeLegacyPrompt(saved.History[:i]))
			}
		}
		prior, err := tx.Run.Query().Where(run.ConversationIDEQ(conversation.ID), run.KindEQ(run.KindOrdinary),
			run.SequenceLT(target.run.Sequence), run.CheckpointNotNil()).Order(ent.Desc(run.FieldSequence)).First(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return source, err
		}
		if prior != nil && len(prior.Checkpoint) != 0 {
			var previous checkpoint
			if err := json.Unmarshal(prior.Checkpoint, &previous); err != nil {
				return source, err
			}
			return cut(removeLegacyPrompt(previous.History))
		}
	}

	project, err := readProject(ctx, tx.Client(), conversation.AccountID, conversation.GroupID)
	if err != nil {
		return source, err
	}
	root := workspaceRoot(project)
	prefix := message.IDLT(target.input[0].ID)
	query := tx.Message.Query().Where(message.ConversationIDEQ(conversation.ID), conversationalMessage(), withoutUndeliveredSubmission())
	if target.run != nil {
		prefix = message.Or(prefix, earlierRunMessage(target.run.Sequence))
		query.Where(message.TurnIDNEQ(target.run.ID))
	}
	rows, err := query.Where(prefix).Order(ent.Desc(message.FieldID)).Limit(200).All(ctx)
	if err != nil {
		return source, err
	}
	files, err := messageBatchFiles(ctx, tx.Client(), conversation.ID, rows...)
	if err != nil {
		return source, err
	}
	type historyRow struct {
		message *ent.Message
		body    string
	}
	var visible []historyRow
	bytes := 0
	for _, row := range rows {
		body, err := historyMessageBody(ctx, tx.Client(), row, root)
		if err != nil {
			return source, err
		}
		body = withHistoryQuote(body, row)
		bytes += len(body) + messageFilesSize(files[row.Key])
		if bytes > 1<<20 && len(visible) > 0 {
			break
		}
		visible = append(visible, historyRow{message: row, body: body})
	}
	slices.Reverse(visible)
	rebuilt := make([]model.Message, 0, len(visible))
	for _, item := range visible {
		row := item.message
		header := messageHeader{id: row.Key, event: row.Role, channel: row.ChannelID, channelLabel: row.ChannelLabel, createdAt: row.CreatedAt, source: row.ChannelSource}
		value := visibleHistoryMessage(header, item.body, files[row.Key], root)
		rebuilt = append(rebuilt, value)
	}
	return cut(rebuilt)
}

func earlierRunMessage(sequence int64) predicate.Message {
	return func(selector *entsql.Selector) {
		prior := entsql.Table(run.Table)
		earlier := entsql.Dialect(selector.Dialect()).Select(prior.C(run.FieldID)).From(prior).
			Where(entsql.And(entsql.ColumnsEQ(prior.C(run.FieldID), selector.C(message.FieldTurnID)),
				entsql.ColumnsEQ(prior.C(run.FieldConversationID), selector.C(message.FieldConversationID)),
				entsql.EQ(prior.C(run.FieldKind), run.KindOrdinary), entsql.LT(prior.C(run.FieldSequence), sequence)))
		selector.Where(entsql.Exists(earlier))
	}
}

func discardRetryOutput(ctx context.Context, tx *ent.Tx, conversation string, target retryTarget) error {
	if target.run != nil {
		if err := tx.ConversationPlan.Update().Where(conversationplan.IDIn(answerMessageKey(target.run.ID), target.run.ID+":answer"),
			conversationplan.ConversationIDEQ(conversation), conversationplan.StateEQ(planPending)).SetState(planDiscarded).Exec(ctx); err != nil {
			return err
		}
	}
	if target.run == nil {
		boundary, err := inheritedInputBoundary(ctx, tx.Client(), target.reply)
		if err != nil {
			return err
		}
		filter := message.And(message.ConversationIDEQ(conversation), message.TurnIDEQ(""),
			message.Or(message.IDEQ(target.reply.ID), message.And(message.IDGT(boundary),
				message.Or(message.RoleEQ("attachment"), message.And(message.RoleEQ("assistant"), message.AttachmentNotNil())))))
		if err := discardRetryMessages(ctx, tx, conversation, filter); err != nil {
			return err
		}
		if _, err := tx.ContextOperation.Delete().Where(contextoperation.ConversationIDEQ(conversation), contextoperation.TurnIDEQ(""),
			contextoperation.AfterMessageSequenceGTE(target.reply.ID)).Exec(ctx); err != nil {
			return err
		}
		_, err = updateBranchBoundary(ctx, tx, conversation)
		return err
	}

	turn := target.run.ID
	if err := tx.ConversationTitleJob.Update().Where(conversationtitlejob.ConversationIDEQ(conversation), conversationtitlejob.TurnIDEQ(turn)).
		ClearTurnID().ClearMessageID().Exec(ctx); err != nil {
		return err
	}
	filter := message.And(message.ConversationIDEQ(conversation), message.TurnIDEQ(turn), message.RoleIn("assistant", "attachment"))
	if err := discardRetryMessages(ctx, tx, conversation, filter); err != nil {
		return err
	}
	if _, err := tx.Event.Delete().Where(event.ConversationIDEQ(conversation), event.TurnIDEQ(turn)).Exec(ctx); err != nil {
		return err
	}
	operations := contextoperation.TurnIDEQ(turn)
	if target.run.FinishedAt > 0 {
		operations = contextoperation.Or(operations, contextoperation.And(contextoperation.TurnIDEQ(""),
			contextoperation.StartedAtGTE(target.run.FinishedAt)))
	}
	if _, err := tx.ContextOperation.Delete().Where(contextoperation.ConversationIDEQ(conversation), operations).Exec(ctx); err != nil {
		return err
	}
	if err := entstore.DeleteRunDeliveries(ctx, tx, turn); err != nil {
		return err
	}
	return tx.Run.DeleteOneID(turn).Exec(ctx)
}

func discardRetryMessages(ctx context.Context, tx *ent.Tx, conversation string, filter predicate.Message) error {
	removed, err := tx.Message.Query().Where(filter).Select(message.FieldKey).Strings(ctx)
	if err != nil || len(removed) == 0 {
		return err
	}
	if _, err := tx.Message.Delete().Where(filter).Exec(ctx); err != nil {
		return err
	}
	for _, key := range removed {
		if err := tx.Message.Update().Where(message.ConversationIDEQ(conversation), message.ReplyToEQ(key)).SetReplyTo("").Exec(ctx); err != nil {
			return err
		}
		if err := tx.Submission.Update().Where(submission.ConversationIDEQ(conversation), submission.ReplyToEQ(key)).SetReplyTo("").Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}
