package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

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

type EditableTurnInput struct {
	MessageID, Draft string
	HasAttachments   bool
}

type TurnInputEdit struct {
	MessageID, Text string
}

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

// RetryTarget returns the only target that can be regenerated in this snapshot.
func RetryTarget(ctx context.Context, tx *ent.Tx, conversation *ent.Conversation) (turnID, messageID string, edit *EditableTurnInput, err error) {
	if conversation.Kind != "ordinary" || conversation.Archived || conversation.Locked || conversation.Paused {
		return "", "", nil, nil
	}
	if err := ensureIdle(ctx, tx, conversation.ID); err != nil {
		if errors.Is(err, ErrBusy) {
			return "", "", nil, nil
		}
		return "", "", nil, err
	}
	blocked, err := hasUnconfirmedRun(ctx, tx.Client(), conversation.ID)
	if err != nil || blocked {
		return "", "", nil, err
	}
	target, err := latestRetryTarget(ctx, tx.Client(), conversation)
	if err != nil || len(target.input) == 0 {
		return "", "", nil, err
	}
	turnID, messageID = target.IDs()
	edit, _, err = editableTurnInput(ctx, tx.Client(), target)
	return turnID, messageID, edit, err
}

func latestRetryTarget(ctx context.Context, client *ent.Client, conversation *ent.Conversation) (retryTarget, error) {
	current, err := client.Run.Query().Where(run.ConversationIDEQ(conversation.ID), run.KindEQ(run.KindOrdinary), run.BackgroundTickEQ(false)).
		Order(ent.Desc(run.FieldSequence)).First(ctx)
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
			submission.StatusIn(submission.StatusQueued, submission.StatusDelivered)).Only(ctx)
		if ent.IsNotFound(err) {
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
	queue := client.Submission.Query().Where(queuedSubmissions(current.ConversationID)...)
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

func editableTurnInput(ctx context.Context, client *ent.Client, target retryTarget) (*EditableTurnInput, *ent.Submission, error) {
	if target.run == nil || (target.run.State != run.StateFailed && target.run.State != run.StateStopped) || len(target.input) != 1 {
		return nil, nil, nil
	}
	input := target.input[0]
	if input.Role != "user" || input.ChannelID != "web" {
		return nil, nil, nil
	}
	files, err := messageBatchFiles(ctx, client, input.ConversationID, input)
	if err != nil {
		return nil, nil, err
	}
	edit := &EditableTurnInput{MessageID: input.Key, Draft: input.Body, HasAttachments: len(files[input.Key]) > 0}
	item, err := client.Submission.Query().Where(submission.ConversationIDEQ(input.ConversationID), submission.KeyEQ(input.Key)).Only(ctx)
	if item != nil {
		edit.Draft = item.Draft
	}
	return edit, item, ent.MaskNotFound(err)
}

func applyTurnInputEdit(ctx context.Context, tx *ent.Tx, target retryTarget, edit TurnInputEdit) error {
	allowed, item, err := editableTurnInput(ctx, tx.Client(), target)
	if err != nil {
		return err
	}
	if allowed == nil || allowed.MessageID != edit.MessageID {
		return ErrStaleRetry
	}
	draft := strings.TrimSpace(edit.Text)
	body := draft
	var skills []ComposerSkill
	if item != nil && len(item.Skills) > 0 {
		if err := json.Unmarshal(item.Skills, &skills); err != nil {
			return err
		}
	}
	if len(skills) > 0 {
		// Web submissions may store skill instructions before the original draft.
		previous := strings.TrimSpace(item.Draft)
		prefix := item.Body
		if previous != "" {
			var found bool
			prefix, found = strings.CutSuffix(item.Body, "\n\n"+previous)
			if !found {
				prefix = ""
			}
		}
		if prefix != "" {
			body = strings.TrimSpace(prefix + "\n\n" + draft)
		}
	}
	if len(body) > maxSubmissionTextBytes || (body == "" && !allowed.HasAttachments) {
		return ErrInvalid
	}
	if err := tx.Message.UpdateOneID(target.input[0].ID).SetBody(body).Exec(ctx); err != nil {
		return err
	}
	if item != nil {
		return tx.Submission.UpdateOneID(item.ID).SetBody(body).SetDraft(draft).Exec(ctx)
	}
	return nil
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
		if err := s.canSubmit(ctx, tx, account, conversation); err != nil {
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
		alias, effort := c.ModelAlias, c.ReasoningEffort
		if selection != nil {
			alias, effort = selection.Alias, selection.Effort
		}
		if s.SelectModel != nil {
			alias, err = s.SelectModel(ctx, tx, alias, effort)
			if selection == nil && effort != "" && errors.Is(err, relay.ErrModel) {
				alias, err = s.SelectModel(ctx, tx, c.ModelAlias, "")
				effort = ""
			}
			if err != nil {
				return err
			}
		}
		source, err := retryHistory(ctx, tx, c, target)
		if err != nil {
			return err
		}
		if err := replaceAgentHistory(ctx, tx, conversation, source.version, source.history); err != nil {
			return err
		}
		if edit != nil {
			if err := applyTurnInputEdit(ctx, tx, target, *edit); err != nil {
				return err
			}
		}
		// Keep the old run in the ordinal calculation, even when it will be removed.
		replacement = id.New("turn")
		if _, err := createQueuedRun(ctx, tx, c, replacement, alias, effort, c.PlanMode); err != nil {
			return err
		}
		if err := discardRetryOutput(ctx, tx, conversation, target); err != nil {
			return err
		}
		for _, input := range target.input {
			if err := tx.Message.Update().Where(message.ConversationIDEQ(conversation), messageBatchRows(input.Key)).
				SetTurnID(replacement).Exec(ctx); err != nil {
				return err
			}
			if err := addRunInput(ctx, tx, input, replacement, false); err != nil {
				return err
			}
			if err := tx.Submission.Update().Where(submission.KeyEQ(input.Key)).SetTurnID(replacement).SetKnowledgeEdit(false).
				SetStatus(submission.StatusSteering).Exec(ctx); err != nil {
				return err
			}
		}
		if err := queueChanged(ctx, s.DB, tx, conversation); err != nil {
			return err
		}
		return insertEvent(ctx, s.DB, tx, conversation, "", TimelineRegeneratedEvent, "")
	})
	if err != nil {
		return "", err
	}
	s.signal()
	return replacement, nil
}

func retryHistory(ctx context.Context, tx *ent.Tx, conversation *ent.Conversation, target retryTarget) (historySource, error) {
	source, err := readHistory(ctx, tx, conversation.ID)
	if err != nil || target.neverReceived {
		return source, err
	}
	if target.run != nil && len(target.run.Checkpoint) != 0 {
		var saved checkpoint
		if err := json.Unmarshal(target.run.Checkpoint, &saved); err != nil {
			return source, err
		}
		for i, message := range saved.History {
			if message.Metadata != nil && message.Metadata.Kind == "user" && message.Metadata.TurnID == target.run.ID {
				source.history = removeLegacyPrompt(saved.History[:i])
				return source, nil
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
			source.history = removeLegacyPrompt(previous.History)
			return source, nil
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
	source.history = make([]model.Message, 0, len(visible))
	for _, item := range visible {
		row := item.message
		header := messageHeader{id: row.Key, event: row.Role, channel: row.ChannelID, channelLabel: row.ChannelLabel, createdAt: row.CreatedAt, source: row.ChannelSource}
		value := visibleHistoryMessage(header, item.body, files[row.Key], root)
		source.history = append(source.history, value)
	}
	return source, nil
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
		if err := tx.ConversationPlan.Update().Where(conversationplan.IDEQ(answerMessageKey(target.run.ID)),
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
