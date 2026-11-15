package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"clara-cloud/internal/db/query"
	"clara-cloud/internal/relay"
	"clara-code/pkg/model"
	"clara-code/pkg/util/id"
)

const TimelineRegeneratedEvent = "timeline.regenerated"

var ErrStaleRetry = errors.New("只能重新生成当前最新一轮回复")

type retryInput struct {
	id       string
	sequence int64
}

type retryTarget struct {
	turnID string
	reply  query.AgentRetryInheritedReplyRow
	input  []retryInput

	// The original input was still queued when the run stopped.
	neverReceived bool
}

// RetryTarget returns the only target that can be regenerated in this snapshot.
func RetryTarget(ctx context.Context, tx *sql.Tx, conversation query.Conversation) (turnID, messageID string, err error) {
	if conversation.Kind != "ordinary" || conversation.Archived != 0 || conversation.Locked != 0 || conversation.Paused != 0 {
		return "", "", nil
	}
	if err := ensureIdle(ctx, tx, conversation.ID); err != nil {
		if errors.Is(err, ErrBusy) {
			return "", "", nil
		}
		return "", "", err
	}
	q := query.New(tx)
	blocked, err := q.AgentHasUnconfirmedRun(ctx, conversation.ID)
	if err != nil || blocked != 0 {
		return "", "", err
	}
	target, err := latestRetryTarget(ctx, q, conversation)
	if err != nil || len(target.input) == 0 {
		return "", "", err
	}
	return target.turnID, target.reply.ID, nil
}

func latestRetryTarget(ctx context.Context, q *query.Queries, conversation query.Conversation) (retryTarget, error) {
	run, err := q.AgentLatestOrdinaryRun(ctx, conversation.ID)
	if err == nil {
		if run.State != "completed" && run.State != "failed" && run.State != "stopped" {
			return retryTarget{}, nil
		}
		rows, err := q.AgentRetryRunInputs(ctx, query.AgentRetryRunInputsParams{ConversationID: conversation.ID, TurnID: run.ID})
		if err != nil {
			return retryTarget{}, err
		}
		target := retryTarget{turnID: run.ID}
		if len(rows) != 0 {
			target.neverReceived = rows[0].Delivered == 0
		}
		for _, row := range rows {
			target.input = append(target.input, retryInput{id: row.ID, sequence: row.Sequence})
		}
		return target, nil
	}
	if !errors.Is(err, sql.ErrNoRows) || conversation.BranchAfterMessageSequence == 0 {
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return retryTarget{}, err
	}

	reply, err := q.AgentRetryInheritedReply(ctx, query.AgentRetryInheritedReplyParams{ConversationID: conversation.ID, BranchBoundary: conversation.BranchAfterMessageSequence})
	if errors.Is(err, sql.ErrNoRows) {
		return retryTarget{}, nil
	}
	if err != nil {
		return retryTarget{}, err
	}
	rows, err := q.AgentRetryInheritedInputs(ctx, query.AgentRetryInheritedInputsParams{ConversationID: conversation.ID, ReplySequence: reply.Sequence})
	if err != nil {
		return retryTarget{}, err
	}
	target := retryTarget{reply: reply}
	for _, row := range rows {
		target.input = append(target.input, retryInput{id: row.ID, sequence: row.Sequence})
	}
	return target, nil
}

func (s *Service) Regenerate(ctx context.Context, account, conversation, turnID, messageID string, selection *ModelSelection) (string, error) {
	if (turnID == "") == (messageID == "") {
		return "", ErrInvalid
	}
	var replacement string
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		c, err := mutableConversation(ctx, q, account, conversation)
		if err != nil {
			return err
		}
		if c.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if c.Archived != 0 {
			return ErrArchived
		}
		if c.Paused != 0 {
			return ErrBusy
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		if err := s.canSubmit(ctx, tx, account, conversation); err != nil {
			return err
		}
		target, err := latestRetryTarget(ctx, q, c)
		if err != nil {
			return err
		}
		if len(target.input) == 0 || turnID != target.turnID || messageID != target.reply.ID {
			return ErrStaleRetry
		}
		if s.QuotaConcurrentTurns > 0 {
			active, err := q.AgentActiveRunCount(ctx, account)
			if err != nil {
				return err
			}
			if active >= int64(s.QuotaConcurrentTurns) {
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
		var stored query.AgentRetryRunCheckpointRow
		if turnID != "" {
			stored, err = q.AgentRetryRunCheckpoint(ctx, query.AgentRetryRunCheckpointParams{ConversationID: conversation, TurnID: turnID})
			if err != nil {
				return err
			}
		}
		source, err := retryHistory(ctx, tx, c, target, stored.Checkpoint)
		if err != nil {
			return err
		}
		if err := replaceAgentHistory(ctx, tx, conversation, source.version, source.history); err != nil {
			return err
		}
		if err := discardRetryOutput(ctx, q, conversation, target, stored.FinishedAt); err != nil {
			return err
		}

		replacement = id.New("turn")
		if err := q.InsertQueuedAgentRun(ctx, query.InsertQueuedAgentRunParams{
			RunID: replacement, ConversationID: conversation, StartedAt: now(),
			ModelAlias: alias, ReasoningEffort: effort, PlanMode: sql.NullInt64{Int64: c.PlanMode, Valid: true},
		}); err != nil {
			return err
		}
		if turnID != "" {
			if err := q.SetAgentRetryGoalTurn(ctx, query.SetAgentRetryGoalTurnParams{
				ConversationID: conversation, PreviousTurn: turnID, ReplacementTurn: replacement,
			}); err != nil {
				return err
			}
		}
		for _, input := range target.input {
			if err := q.ReattachAgentRetryInput(ctx, query.ReattachAgentRetryInputParams{TurnID: replacement, MessageID: input.id, ConversationID: conversation}); err != nil {
				return err
			}
			if err := q.InsertAgentRunInput(ctx, query.InsertAgentRunInputParams{TurnID: replacement, MessageID: input.id}); err != nil {
				return err
			}
			if err := q.SteerAgentSubmission(ctx, query.SteerAgentSubmissionParams{TurnID: replacement, ID: input.id}); err != nil {
				return err
			}
		}
		if err := queueChanged(ctx, tx, conversation); err != nil {
			return err
		}
		return insertEvent(ctx, tx, conversation, "", TimelineRegeneratedEvent, "")
	})
	if err != nil {
		return "", err
	}
	s.signal()
	return replacement, nil
}

func retryHistory(ctx context.Context, tx *sql.Tx, conversation query.Conversation, target retryTarget, rawCheckpoint []byte) (historySource, error) {
	q := query.New(tx)
	source, err := readHistory(ctx, tx, conversation.ID)
	if err != nil || target.neverReceived {
		return source, err
	}
	if len(rawCheckpoint) != 0 {
		var saved checkpoint
		if err := json.Unmarshal(rawCheckpoint, &saved); err != nil {
			return source, err
		}
		for i, message := range saved.History {
			if message.Metadata != nil && message.Metadata.Kind == "user" && message.Metadata.TurnID == target.turnID {
				source.history = removeLegacyPrompt(saved.History[:i])
				return source, nil
			}
		}
		raw, err := q.AgentPreviousRetryCheckpoint(ctx, target.turnID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return source, err
		}
		if len(raw) != 0 {
			var previous checkpoint
			if err := json.Unmarshal(raw, &previous); err != nil {
				return source, err
			}
			source.history = removeLegacyPrompt(previous.History)
			return source, nil
		}
	}

	project, err := readProject(ctx, q, conversation.AccountID, conversation.GroupID)
	if err != nil {
		return source, err
	}
	root := workspaceRoot(project)
	rows, err := q.AgentRetryVisiblePrefix(ctx, query.AgentRetryVisiblePrefixParams{
		ConversationID: conversation.ID, TurnID: target.turnID,
		BeforeSequence: target.input[0].sequence, ProjectWorkspace: flag(root != ""),
	})
	if err != nil {
		return source, err
	}
	source.history = make([]model.Message, 0, len(rows))
	bytes := 0
	first := len(rows)
	for first > 0 {
		row := rows[first-1]
		bytes += len(row.Body) + len(row.Attachments) + len(row.QuestionQuote)
		if bytes > 1<<20 && first != len(rows) {
			break
		}
		first--
	}
	for _, row := range rows[first:] {
		header := messageHeader{id: row.ID, event: row.Role, channel: row.ChannelID, createdAt: row.CreatedAt}
		message, err := visibleHistoryMessage(header, withQuestionQuote(row.Body, row.QuestionQuote), row.Attachments, root)
		if err != nil {
			return source, err
		}
		source.history = append(source.history, message)
	}
	return source, nil
}

func discardRetryOutput(ctx context.Context, q *query.Queries, conversation string, target retryTarget, finishedAt int64) error {
	if target.turnID == "" {
		removed, err := q.DiscardAgentRetryInheritedMessages(ctx, query.DiscardAgentRetryInheritedMessagesParams{
			ConversationID: conversation, ReplyID: target.reply.ID, ReplySequence: target.reply.Sequence,
		})
		if err != nil {
			return err
		}
		if err := clearRetryReferences(ctx, q, conversation, removed); err != nil {
			return err
		}
		if err := q.DiscardAgentRetryContextOperations(ctx, query.DiscardAgentRetryContextOperationsParams{
			ConversationID: conversation, AfterSequence: target.reply.Sequence,
		}); err != nil {
			return err
		}
		return q.SetAgentBranchBoundary(ctx, conversation)
	}

	turn := target.turnID
	if err := q.ResetAgentRetryTitle(ctx, query.ResetAgentRetryTitleParams{ConversationID: conversation, TurnID: sql.NullString{String: turn, Valid: true}}); err != nil {
		return err
	}
	removed, err := q.DiscardAgentRetryRunMessages(ctx, query.DiscardAgentRetryRunMessagesParams{ConversationID: conversation, TurnID: turn})
	if err != nil {
		return err
	}
	if err := clearRetryReferences(ctx, q, conversation, removed); err != nil {
		return err
	}
	if err := q.DiscardAgentRetryRunEvents(ctx, query.DiscardAgentRetryRunEventsParams{ConversationID: conversation, TurnID: turn}); err != nil {
		return err
	}
	if err := q.DiscardAgentRetryContextOperations(ctx, query.DiscardAgentRetryContextOperationsParams{
		ConversationID: conversation, TurnID: turn, AfterTime: finishedAt,
	}); err != nil {
		return err
	}
	return q.DiscardAgentRetryRun(ctx, query.DiscardAgentRetryRunParams{ConversationID: conversation, TurnID: turn})
}

func clearRetryReferences(ctx context.Context, q *query.Queries, conversation string, removed []string) error {
	for _, message := range removed {
		if err := q.ClearAgentRetryMessageReference(ctx, query.ClearAgentRetryMessageReferenceParams{ConversationID: conversation, RemovedID: message}); err != nil {
			return err
		}
		if err := q.ClearAgentRetrySubmissionReference(ctx, query.ClearAgentRetrySubmissionReferenceParams{ConversationID: conversation, RemovedID: message}); err != nil {
			return err
		}
	}
	return nil
}
