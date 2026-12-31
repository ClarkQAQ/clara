package events

import (
	"context"

	ent "clara/ent/cloud"
	"clara/internal/selected/chat/cloud/host"
	store "clara/internal/store/cloud"
)

func QueueChanged(ctx context.Context, db *store.Store, tx *ent.Tx, conversation string) error {
	chat, err := tx.Conversation.UpdateOneID(conversation).AddQueueVersion(1).SetUpdatedAt(host.Now()).Save(ctx)
	if err != nil {
		return err
	}
	if !chat.Temporary {
		db.NotifyAccountActivityAfterCommit(tx, chat.AccountID)
	}
	return InsertEvent(ctx, db, tx, conversation, "", "queue", "")
}
