package entstore

import (
	"context"
	"slices"

	"clara-cloud/ent"
	"clara-cloud/ent/channeldelivery"
	"clara-cloud/ent/run"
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
	}
	return nil
}
