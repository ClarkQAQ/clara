package agent

import (
	"context"
	"database/sql"
	"encoding/json"

	"clara-cloud/internal/db/query"
)

const (
	feedbackNone int64 = iota
	feedbackPositive
	feedbackNegative
)

type feedbackEvent struct {
	ID       string `json:"id"`
	Feedback int64  `json:"feedback"`
	Disliked bool   `json:"disliked"`
}

func (s *Service) SetMessageFeedback(ctx context.Context, account, conversation, message string, feedback int64) (int64, error) {
	if feedback < feedbackNone || feedback > feedbackNegative {
		return 0, ErrInvalid
	}
	disliked := feedback == feedbackNegative
	body, err := json.Marshal(feedbackEvent{ID: message, Feedback: feedback, Disliked: disliked})
	if err != nil {
		return 0, err
	}
	var revision int64
	err = s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		chat, err := mutableConversation(ctx, q, account, conversation)
		if err != nil {
			return err
		}
		if chat.Kind != "ordinary" {
			return sql.ErrNoRows
		}
		if chat.Temporary != 0 {
			return ErrTemporaryConversation
		}
		target, err := q.AgentFeedbackTarget(ctx, query.AgentFeedbackTargetParams{MessageID: message, ConversationID: conversation})
		if err != nil {
			return err
		}
		if target.Feedback == feedback && (feedback == feedbackNone || target.FeedbackRevision != 0) {
			revision = target.FeedbackRevision
			return nil
		}

		at := now()
		revision, err = q.InsertAgentFeedbackEvent(ctx, query.InsertAgentFeedbackEventParams{
			ConversationID: conversation, Body: string(body), CreatedAt: at,
		})
		if err != nil {
			return err
		}
		if err := q.UpdateAgentMessageFeedback(ctx, query.UpdateAgentMessageFeedbackParams{
			MessageID: message, ConversationID: conversation, Feedback: feedback, FeedbackRevision: revision, Disliked: flag(disliked),
		}); err != nil {
			return err
		}
		if feedback == feedbackNone {
			return q.WithdrawMessageFeedback(ctx, query.WithdrawMessageFeedbackParams{MessageID: message, UpdatedAt: at})
		}

		firstFeedbackID, err := q.SaveMessageFeedback(ctx, query.SaveMessageFeedbackParams{
			ID: revision, AccountID: account, ConversationID: conversation, ConversationTitle: chat.Title, MessageID: message, Feedback: feedback, Now: at,
		})
		if err != nil {
			return err
		}
		// Existing feedback keeps the ID and snapshot of its first submission.
		if firstFeedbackID != revision {
			return nil
		}
		return q.CaptureMessageFeedbackSnapshot(ctx, query.CaptureMessageFeedbackSnapshotParams{
			FeedbackID: firstFeedbackID, ConversationID: conversation, TargetSequence: target.Sequence, TargetCreatedAt: target.CreatedAt,
		})
	})
	if err != nil {
		return 0, err
	}
	return revision, nil
}
