package checkpoint

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversationplan"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/model"
)

const (
	PlanPending   = "pending"
	PlanRunning   = "running"
	PlanPaused    = "paused"
	PlanBlocked   = "blocked"
	PlanCompleted = "completed"
	PlanDiscarded = "discarded"
)

func CheckpointPlanClock(ctx context.Context, tx *ent.Tx, j turnstate.Job, at int64, stop bool) error {
	if j.PlanID == "" {
		return nil
	}
	row, err := tx.ConversationPlan.Query().Where(conversationplan.IDEQ(j.PlanID),
		conversationplan.TurnIDEQ(j.Turn), conversationplan.StateEQ(PlanRunning), conversationplan.RunningSinceGT(0)).
		Select(conversationplan.FieldRunningSince).Only(ctx)
	if err != nil {
		return ent.MaskNotFound(err)
	}
	next := at
	if stop {
		next = 0
	}
	return tx.ConversationPlan.UpdateOneID(j.PlanID).AddDurationMs(max(0, at-row.RunningSince)).SetRunningSince(next).Exec(ctx)
}

func (state *State) AppendPlanContinuation(turn string) {
	continuation := model.NewUserMessage("Continue executing the approved plan. Make concrete progress on the remaining steps. Report verified completion or a concrete blocker in codemode with await tools.clara__plan__update(args).")
	continuation.Metadata = &model.MessageMetadata{Kind: model.MessageKindInternalTurn, TurnID: turn}
	state.AppendPendingInputs(continuation)
}
