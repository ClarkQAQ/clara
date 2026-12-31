package events

import (
	"context"

	ent "clara/ent/cloud"
	"clara/internal/selected/chat/cloud/host"
	store "clara/internal/store/cloud"
)

func LockOwnedConversation(ctx context.Context, db *store.Store, tx *ent.Tx, account, conversation string) (*ent.Conversation, error) {
	value, err := db.LockConversation(ctx, tx, conversation)
	if err == nil && value.AccountID != account {
		return nil, &ent.NotFoundError{}
	}
	return value, err
}

func MutableConversation(ctx context.Context, db *store.Store, tx *ent.Tx, account, conversation string) (*ent.Conversation, error) {
	value, err := LockOwnedConversation(ctx, db, tx, account, conversation)
	if err == nil && value.Locked {
		return nil, host.ErrLocked
	}
	return value, err
}
