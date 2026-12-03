package entstore

import (
	"context"
	"slices"

	"clara/internal/db/ent"
	"clara/internal/db/ent/channeldelivery"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/run"
	"entgo.io/ent/dialect/sql"
)

func DeleteRunDeliveries(ctx context.Context, tx *ent.Tx, runIDs ...string) error {
	for batch := range slices.Chunk(runIDs, 500) {
		if _, err := tx.ChannelDelivery.Delete().Where(channeldelivery.TurnIDIn(batch...)).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

func DeleteConversationDeliveries(ctx context.Context, tx *ent.Tx, conversationIDs ...string) error {
	for batch := range slices.Chunk(conversationIDs, 500) {
		ids, err := tx.Run.Query().Where(run.ConversationIDIn(batch...)).IDs(ctx)
		if err != nil {
			return err
		}
		if err := DeleteRunDeliveries(ctx, tx, ids...); err != nil {
			return err
		}
		if _, err := tx.ChannelDelivery.Delete().Where(channeldelivery.TurnIDEQ(""), func(s *sql.Selector) {
			messages := sql.Table(message.Table)
			keys := sql.Select(messages.C(message.FieldKey)).From(messages)
			message.ConversationIDIn(batch...)(keys)
			message.TurnIDEQ("")(keys)
			s.Where(sql.In(s.C(channeldelivery.FieldMessageID), keys))
		}).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}
