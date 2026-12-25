package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"

	ent "clara/ent/cloud"
	"clara/ent/cloud/desktopdevice"
	"clara/ent/cloud/run"
	"clara/ent/cloud/session"
	"clara/ent/cloud/turninput"
	"clara/internal/device"
	"clara/pkg/core"
	"clara/pkg/model"
)

var errDesktopUnknown = errors.New("device execution outcome unknown")

func desktopUnknownStatus() string {
	return storedStatus(device.DesktopOutcomeUnknown, "The device may have executed this request. Check the device and any partial output before confirming. Do not repeat the operation until verified.")
}

func sameDesktopLogin(ctx context.Context, client *ent.Client, account string, identity device.DesktopIdentity) (bool, error) {
	return client.Session.Query().Where(session.IDEQ(identity.Session), session.AccountIDEQ(account),
		session.DesktopEQ(true), session.ClientIDEQ(identity.ID)).Exist(ctx)
}

func (s *Service) waitForDesktop(ctx context.Context, tx *ent.Tx, j job, state *checkpoint, failure device.DesktopFailure) (bool, error) {
	if failure.Reason != device.DesktopNotDispatched || failure.Session == "" || j.runtimeMode != core.Persistent || j.temporary || j.tick != nil {
		return false, nil
	}
	valid, err := sameDesktopLogin(ctx, tx.Client(), j.account, failure.DesktopIdentity)
	if err != nil || !valid {
		return false, err
	}
	enabled, err := tx.DesktopDevice.Query().Where(desktopdevice.AccountIDEQ(j.account), desktopdevice.DeviceIDEQ(failure.ID), desktopdevice.EnabledEQ(true)).Exist(ctx)
	if err != nil || !enabled {
		return false, err
	}
	pending, err := tx.TurnInput.Query().Where(turninput.TurnIDEQ(j.turn), turninput.DeliveredEQ(false)).Exist(ctx)
	if err != nil || pending {
		return false, err
	}
	state.DevicePin = &failure.DesktopIdentity
	if err := tx.Run.UpdateOneID(j.turn).SetWaitingDeviceID(failure.ID).SetWaitingDeviceSession(failure.Session).Exec(ctx); err != nil {
		return false, err
	}
	s.DB.NotifyAccountActivityAfterCommit(tx, j.account)
	return true, insertEvent(ctx, s.DB, tx, j.conversation, j.turn, "state", "waiting_for_device")
}

// A new user instruction may interrupt a wait. A revoked login must settle
// without issuing anything, even if another login now uses the same device ID.
func (s *Service) desktopWake(ctx context.Context, client *ent.Client, account string, row *ent.Run) (ready, revoked bool, err error) {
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
	pending, err := client.TurnInput.Query().Where(turninput.TurnIDEQ(row.ID), turninput.DeliveredEQ(false)).Exist(ctx)
	return pending, false, err
}

func (s *Service) resumeDesktop(ctx context.Context, tx *ent.Tx, j job, current *ent.Run, state *checkpoint) (bool, error) {
	ready, revoked, err := s.desktopWake(ctx, tx.Client(), j.account, current)
	if err != nil || !ready {
		return false, err
	}
	if revoked {
		detail := storedStatus(device.DesktopSessionChanged, "The original device login is no longer available. The waiting request was not sent.")
		return false, finishTurn(ctx, s.DB, tx, j, state, "stopped", detail)
	}
	if err := tx.Run.UpdateOneID(j.turn).SetWaitingDeviceID("").SetWaitingDeviceSession("").Exec(ctx); err != nil {
		return false, err
	}
	s.DB.NotifyAccountActivityAfterCommit(tx, j.account)
	body := fmt.Sprintf("The wait for device %q ended. Check current device availability and new user instructions. Continue only the unsent work on the original device in its original directory. Do not repeat any completed operations.", current.WaitingDeviceID)
	msg := model.NewUserMessage(body)
	msg.Metadata = &model.MessageMetadata{Kind: "context"}
	state.appendPendingInputs(msg)
	return true, writeCheckpoint(ctx, s.DB, tx, j, state)
}

// Stop may have moved the row to stopping while a request was in flight.
// Save the actual output and outcome before stop finalization reads the row.
func (s *Service) recordDesktopInterruption(ctx context.Context, j job, state *checkpoint, sequence int64, result model.ToolResultContent, usage model.Usage) error {
	state.DeviceUnknown = true
	write := context.WithoutCancel(ctx)
	var callErr error
	if sequence == 0 {
		for _, msg := range state.Staged {
			for _, part := range msg.Content {
				if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && call.ToolCallID == result.ToolCallID {
					sequence, callErr = s.recordToolCall(write, j, model.ToolCallContent{ToolName: call.ToolName, ToolCallID: call.ToolCallID, Input: call.Input})
				}
			}
		}
	}
	err := s.DB.Write(write, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(write, tx, j.account); err != nil {
			return err
		}
		if _, err := s.DB.LockConversation(write, tx, j.conversation); err != nil {
			return err
		}
		row, err := tx.Run.Query().Where(run.IDEQ(j.turn), run.StateIn(run.StateRunning, run.StateStopping)).Only(write)
		if err != nil {
			return err
		}
		if j.tick != nil {
			// Heartbeats have no conversation checkpoint. Retain the unresolved
			// outcome even if the server restarts before heartbeat settlement.
			if err := tx.Run.UpdateOneID(j.turn).SetError(desktopUnknownStatus()).Exec(write); err != nil {
				return err
			}
		}
		if err := writeCheckpointForState(write, s.DB, tx, j, state, row.State); err != nil {
			return err
		}
		if sequence != 0 {
			if err := recordToolResult(write, s.DB, tx, j, sequence, result); err != nil {
				return err
			}
		}
		return recordUsage(write, tx, j.account, usage)
	})
	return errors.Join(errDesktopUnknown, callErr, err)
}

// A heartbeat has no ordinary tool checkpoint. Keep a marker from the first
// outstanding mutation until the last final response, even across concurrent calls.
func (s *Service) tickDesktopMarker(j job) func(context.Context, bool) error {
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
				status = desktopUnknownStatus()
			}
			if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
				n, err := tx.Run.Update().Where(run.IDEQ(j.turn), run.BackgroundTickEQ(true), run.StateEQ(run.StateRunning)).SetError(status).Save(ctx)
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
