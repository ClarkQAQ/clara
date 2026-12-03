package agent

import (
	"context"
	"strconv"

	"clara/internal/db/ent"
	"clara/internal/db/entstore"
)

func lockOwnedConversation(ctx context.Context, store *entstore.Store, tx *ent.Tx, account, conversation string) (*ent.Conversation, error) {
	value, err := store.LockConversation(ctx, tx, conversation)
	if err == nil && value.AccountID != account {
		return nil, &ent.NotFoundError{}
	}
	return value, err
}

func mutableConversation(ctx context.Context, store *entstore.Store, tx *ent.Tx, account, conversation string) (*ent.Conversation, error) {
	value, err := lockOwnedConversation(ctx, store, tx, account, conversation)
	if err == nil && value.Locked {
		return nil, ErrLocked
	}
	return value, err
}

func (s *Service) SetLocked(ctx context.Context, account, conversation string, locked bool) (*ent.Conversation, error) {
	var value *ent.Conversation
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		var err error
		value, err = lockOwnedConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if value.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if value.Temporary {
			return ErrTemporaryConversation
		}
		if value.Locked == locked {
			return nil
		}
		if locked {
			if err := ensureIdle(ctx, tx, conversation); err != nil {
				return err
			}
		}
		value.Locked = locked
		if err := tx.Conversation.UpdateOneID(conversation).SetLocked(locked).Exec(ctx); err != nil {
			return err
		}
		s.DB.NotifyAccountActivityAfterCommit(tx, account)
		return insertEvent(ctx, s.DB, tx, conversation, "", "lock", strconv.FormatBool(locked))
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
