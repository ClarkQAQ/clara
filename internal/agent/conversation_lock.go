package agent

import (
	"context"
	"database/sql"
	"strconv"

	"clara-cloud/internal/db/query"
)

func mutableConversation(ctx context.Context, q *query.Queries, account, conversation string) (query.Conversation, error) {
	value, err := q.Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
	if err == nil && value.Locked != 0 {
		return query.Conversation{}, ErrLocked
	}
	return value, err
}

func (s *Service) SetLocked(ctx context.Context, account, conversation string, locked bool) (query.Conversation, error) {
	var value query.Conversation
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		var err error
		value, err = q.Conversation(ctx, query.ConversationParams{AccountID: account, ID: conversation})
		if err != nil {
			return err
		}
		if value.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if value.Temporary != 0 {
			return ErrTemporaryConversation
		}
		if value.Locked == flag(locked) {
			return nil
		}
		if locked {
			if err := ensureIdle(ctx, tx, conversation); err != nil {
				return err
			}
		}
		value.Locked = flag(locked)
		if err := q.SetConversationLocked(ctx, query.SetConversationLockedParams{ID: conversation, Locked: value.Locked}); err != nil {
			return err
		}
		return insertEvent(ctx, tx, conversation, "", "lock", strconv.FormatBool(locked))
	})
	if err == nil {
		if locked {
			s.cancelConversationTitle(conversation)
		} else {
			s.signal()
		}
	}
	return value, err
}
