package chatapi

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/claramessagereaction"
	"clara/ent/cloud/message"
	v1 "clara/internal/rpc/cloud/v1"
)

type ClaraTimeline struct {
	ReactionsAfter   int64
	Reactions        []*v1.ClaraMessageReactionState
	HeartbeatRunning bool
}

func (r *ClaraTimeline) LoadReactions(ctx context.Context, tx *ent.Tx, conversation string, messages []*ent.Message) error {
	ids := make([]int64, 0, len(messages))
	for _, message := range messages {
		ids = append(ids, message.ID)
	}
	selected := claramessagereaction.MessageIDIn(ids...)
	if r.ReactionsAfter >= 0 {
		selected = claramessagereaction.Or(selected, claramessagereaction.And(claramessagereaction.VersionGT(r.ReactionsAfter),
			claramessagereaction.HasMessageWith(message.ConversationIDEQ(conversation))))
	}
	values, err := tx.ClaraMessageReaction.Query().Where(selected).Order(ent.Asc(claramessagereaction.FieldVersion)).
		WithMessage(func(q *ent.MessageQuery) { q.Select(message.FieldKey) }).All(ctx)
	if err != nil {
		return err
	}
	for _, value := range values {
		r.Reactions = append(r.Reactions, &v1.ClaraMessageReactionState{
			MessageId: value.Edges.Message.Key, UserEmoji: value.UserEmoji, ClaraEmoji: value.ClaraEmoji, Version: value.Version,
		})
	}
	return nil
}
