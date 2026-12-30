package image

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/run"
)

func EnsureFileSendRunning(ctx context.Context, tx *ent.Tx, conversation, turn string) error {
	running, err := tx.Run.Query().Where(run.IDEQ(turn), run.ConversationIDEQ(conversation), run.StateEQ(run.StateRunning)).Exist(ctx)
	if err == nil && !running {
		return context.Canceled
	}
	return err
}
