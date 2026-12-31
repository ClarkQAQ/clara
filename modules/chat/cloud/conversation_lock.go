package conversation

import (
	"context"
	"strconv"

	ent "clara/ent/cloud"
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/host"
)

func (s *Service) SetLocked(ctx context.Context, account, conversation string, locked bool) (*ent.Conversation, error) {
	var value *ent.Conversation
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		var err error
		value, err = runevents.LockOwnedConversation(ctx, s.DB, tx, account, conversation)
		if err != nil {
			return err
		}
		if value.Kind != "ordinary" {
			return host.ErrNotOrdinary
		}
		if value.Temporary {
			return ErrTemporaryConversation
		}
		if value.Locked == locked {
			return nil
		}
		if locked {
			if err := runevents.EnsureIdle(ctx, tx, conversation); err != nil {
				return err
			}
		}
		value.Locked = locked
		if err := tx.Conversation.UpdateOneID(conversation).SetLocked(locked).Exec(ctx); err != nil {
			return err
		}
		s.DB.NotifyAccountActivityAfterCommit(tx, account)
		return runevents.InsertEvent(ctx, s.DB, tx, conversation, "", "lock", strconv.FormatBool(locked))
	})
	if err == nil {
		if locked {
			s.Titles.CancelConversationTitle(conversation)
		} else {
			s.Signal()
		}
	}
	return value, err
}
