package execution

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/run"
	"clara/internal/selected/channels/agent"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/core"
)

func (s *Service) recoverCommittedEffects(ctx context.Context, client *ent.Client, j turnstate.Job, state *checkpoint.State) error {
	if err := messaging.RecoverDeliveries(ctx, client, j.Turn, state); err != nil {
		return err
	}
	return s.Tools.Extra.RecoverEffects(ctx, client, j, state)
}

// Preserve committed receipts and pair interrupted calls before settling only
// this turn. The next input starts normally, with no script left to replay.
func (s *Service) stopRetiredTool(ctx context.Context, j turnstate.Job, state *checkpoint.State) error {
	if err := s.recoverCommittedEffects(ctx, s.DB.Client, j, state); err != nil {
		return err
	}
	if err := chats.RecoverStoppedQuestions(ctx, s.DB.Client, j.Turn, state); err != nil {
		return err
	}
	state.RecoveryBlocked = true
	// Pair the outer codemode call without losing evidence of completed inner calls.
	for id := range core.SavedScriptReceipts(state.Script) {
		delete(state.Effects, id)
	}
	state.Script = nil
	state.Rewrite = nil
	if detail := state.RecoverPendingInterruption(); detail != "" {
		return s.Finish(ctx, j, state, "interrupted", detail)
	}
	return s.Finish(ctx, j, state, "stopped", host.StoredStatus("tool_retired", "This turn used a retired tool. Send a new message to continue."))
}

func (s *Service) FinishStoppedTurn(ctx context.Context, tx *ent.Tx, identity turnstate.Identity, current *ent.Run) error {
	j := turnstate.Job{Identity: identity}
	state, err := checkpoint.ReadRunCheckpoint(ctx, tx.Client(), j.Conversation, current.Checkpoint)
	if err != nil {
		return err
	}
	if err := s.recoverCommittedEffects(ctx, tx.Client(), j, state); err != nil {
		return err
	}
	if err := chats.RecoverStoppedQuestions(ctx, tx.Client(), j.Turn, state); err != nil {
		return err
	}
	if err := s.Activity.SettleOpenActivities(ctx, tx, j, state); err != nil {
		return err
	}
	state.Script = nil
	status, detail := string(run.StateStopped), ""
	if state.RecoverPending() {
		status, detail = string(run.StateInterrupted), host.StoredStatus("operation_outcome_unknown", "The outcome of an operation is unknown. Verify it before confirming to continue.")
	}
	if state.DeviceUnknown {
		status, detail = string(run.StateInterrupted), checkpoint.DesktopUnknownStatus()
	}
	state.Rewrite = nil
	return finishTurnForState(ctx, s.DB, tx, j, state, status, detail, run.StateStopping)
}
