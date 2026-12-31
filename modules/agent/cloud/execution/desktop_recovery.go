package execution

import (
	"context"
	"errors"
	"fmt"
	"sync"

	ent "clara/ent/cloud"
	"clara/ent/cloud/desktopdevice"
	"clara/ent/cloud/run"
	"clara/ent/cloud/session"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/activity"
	"clara/internal/selected/chat/cloud/checkpoint"
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	accounting "clara/internal/selected/chat/cloud/usage"
	"clara/internal/selected/devices/cloud"
	"clara/pkg/core"
	"clara/pkg/model"
)

var ErrDesktopUnknown = errors.New("device execution outcome unknown")

func sameDesktopLogin(ctx context.Context, client *ent.Client, account string, identity device.DesktopIdentity) (bool, error) {
	return client.Session.Query().Where(session.IDEQ(identity.Session), session.AccountIDEQ(account),
		session.DesktopEQ(true), session.ClientIDEQ(identity.ID)).Exist(ctx)
}

func (s *Service) waitForDesktop(ctx context.Context, tx *ent.Tx, j turnstate.Job, state *checkpoint.State, failure device.DesktopFailure) (bool, error) {
	if failure.Reason != device.DesktopNotDispatched || failure.Session == "" || j.RuntimeMode != core.Persistent || j.Temporary || j.Tick != nil {
		return false, nil
	}
	valid, err := sameDesktopLogin(ctx, tx.Client(), j.Account, failure.DesktopIdentity)
	if err != nil || !valid {
		return false, err
	}
	enabled, err := tx.DesktopDevice.Query().Where(desktopdevice.AccountIDEQ(j.Account), desktopdevice.DeviceIDEQ(failure.ID), desktopdevice.EnabledEQ(true)).Exist(ctx)
	if err != nil || !enabled {
		return false, err
	}
	pending, err := chats.HasWaitingInput(ctx, tx.Client(), j.Turn)
	if err != nil || pending {
		return false, err
	}
	state.DevicePin = &failure.DesktopIdentity
	if err := tx.Run.UpdateOneID(j.Turn).SetWaitingDeviceID(failure.ID).SetWaitingDeviceSession(failure.Session).Exec(ctx); err != nil {
		return false, err
	}
	if err := checkpoint.CheckpointPlanClock(ctx, tx, j, host.Now(), true); err != nil {
		return false, err
	}
	s.DB.NotifyAccountActivityAfterCommit(tx, j.Account)
	return true, runevents.InsertEvent(ctx, s.DB, tx, j.Conversation, j.Turn, "state", "waiting_for_device")
}

// A new user instruction may interrupt a wait. A revoked login must settle
// without issuing anything, even if another login now uses the same device ID.
func (s *Service) DesktopWake(ctx context.Context, client *ent.Client, account string, row *ent.Run) (ready, revoked bool, err error) {
	if row.WaitingDeviceID == "" {
		return true, false, nil
	}
	identity := device.DesktopIdentity{ID: row.WaitingDeviceID, Session: row.WaitingDeviceSession}
	valid, err := sameDesktopLogin(ctx, client, account, identity)
	if err != nil || !valid {
		return !valid, !valid, err
	}
	if s.Devices.DesktopReady(account, identity.ID, identity.Session) {
		enabled, err := client.DesktopDevice.Query().Where(desktopdevice.AccountIDEQ(account), desktopdevice.DeviceIDEQ(identity.ID), desktopdevice.EnabledEQ(true)).Exist(ctx)
		return enabled, false, err
	}
	pending, err := chats.HasWaitingInput(ctx, client, row.ID)
	return pending, false, err
}

func (s *Service) resumeDesktop(ctx context.Context, tx *ent.Tx, j turnstate.Job, current *ent.Run, state *checkpoint.State) (bool, error) {
	ready, revoked, err := s.DesktopWake(ctx, tx.Client(), j.Account, current)
	if err != nil || !ready {
		return false, err
	}
	if revoked {
		detail := host.StoredStatus(device.DesktopSessionChanged, "The original device login is no longer available. The waiting request was not sent.")
		return false, finishTurn(ctx, s.DB, tx, j, state, "stopped", detail)
	}
	if err := tx.Run.UpdateOneID(j.Turn).SetWaitingDeviceID("").SetWaitingDeviceSession("").Exec(ctx); err != nil {
		return false, err
	}
	s.DB.NotifyAccountActivityAfterCommit(tx, j.Account)
	body := fmt.Sprintf("The wait for device %q ended. Check current device availability and new user instructions. Continue only the unsent work on the original device in its original directory. Do not repeat any completed operations.", current.WaitingDeviceID)
	msg := model.NewUserMessage(body)
	msg.Metadata = &model.MessageMetadata{Kind: "context"}
	state.AppendPendingInputs(msg)
	return true, checkpoint.WriteCheckpoint(ctx, s.DB, tx, j, state)
}

// Stop may have moved the row to stopping while a request was in flight.
// Save the actual output and outcome before stop finalization reads the row.
func (s *Service) recordDesktopInterruption(ctx context.Context, j turnstate.Job, state *checkpoint.State, sequence int64, result model.ToolResultContent, usage model.Usage) error {
	state.DeviceUnknown = true
	write := context.WithoutCancel(ctx)
	var callErr error
	if sequence == 0 {
		for _, msg := range state.Staged {
			for _, part := range msg.Content {
				if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && call.ToolCallID == result.ToolCallID {
					sequence, callErr = s.Activity.RecordToolCall(write, j, model.ToolCallContent{ToolName: call.ToolName, ToolCallID: call.ToolCallID, Input: call.Input})
				}
			}
		}
	}
	err := s.DB.Write(write, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(write, tx, j.Account); err != nil {
			return err
		}
		if _, err := s.DB.LockConversation(write, tx, j.Conversation); err != nil {
			return err
		}
		row, err := tx.Run.Query().Where(run.IDEQ(j.Turn), run.StateIn(run.StateRunning, run.StateStopping)).Only(write)
		if err != nil {
			return err
		}
		if j.Tick != nil {
			// Heartbeats have no conversation checkpoint. Retain the unresolved
			// outcome even if the server restarts before heartbeat settlement.
			if err := tx.Run.UpdateOneID(j.Turn).SetError(checkpoint.DesktopUnknownStatus()).Exec(write); err != nil {
				return err
			}
		}
		if err := checkpoint.WriteCheckpointForState(write, s.DB, tx, j, state, row.State); err != nil {
			return err
		}
		if sequence != 0 {
			if err := activity.RecordToolResult(write, s.DB, tx, j, sequence, result); err != nil {
				return err
			}
		}
		return accounting.RecordUsage(write, tx, j.Account, usage)
	})
	return errors.Join(ErrDesktopUnknown, callErr, err)
}

// A heartbeat has no ordinary tool checkpoint. Keep a marker from the first
// outstanding mutation until the last final response, even across concurrent calls.
func (s *Service) TickDesktopMarker(j turnstate.Job) func(context.Context, bool) error {
	var mu sync.Mutex
	pending := 0
	return func(ctx context.Context, begin bool) error {
		mu.Lock()
		defer mu.Unlock()
		next := pending - 1
		if begin {
			next = pending + 1
		}
		if pending == 0 || next == 0 {
			status := ""
			if begin {
				status = checkpoint.DesktopUnknownStatus()
			}
			if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
				n, err := tx.Run.Update().Where(run.IDEQ(j.Turn), run.BackgroundTickEQ(true), run.StateEQ(run.StateRunning)).SetError(status).Save(ctx)
				if err == nil && n == 0 {
					return context.Canceled
				}
				return err
			}); err != nil {
				return err
			}
		}
		pending = next
		return nil
	}
}
