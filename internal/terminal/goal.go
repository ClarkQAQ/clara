package terminal

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"clara/internal/coding"
	"clara/internal/session"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
)

type goalRequest struct {
	objective   string
	attachments []session.Attachment
}

func (a *app) startGoal(objective string) {
	if a.mode == prompt.Plan {
		a.notice(errors.New("switch to Agent mode before starting a goal"))
		return
	}
	if objective == "" {
		a.notice(errors.New("usage: /goal OBJECTIVE or /goal cancel"))
		return
	}
	request := goalRequest{objective: objective, attachments: a.attachments}
	if a.run == nil {
		a.startGoalTurn(request)
		return
	}
	if !a.runHasGoal {
		a.notice(errors.New("finish or cancel the current turn before using /goal"))
		a.setDraft("/goal "+objective, request.attachments)
		return
	}
	if err := a.validateGoalReplacement(request); err != nil {
		a.notice(fmt.Errorf("cannot start goal: %w", err))
		a.setDraft("/goal "+objective, request.attachments)
		return
	}
	a.pendingGoal = &request
	a.attachments = nil
	a.cancelTurn()
}

func (a *app) validateGoalReplacement(request goalRequest) error {
	if err := tool.ValidateGoalObjective(request.objective); err != nil {
		return err
	}
	if len(request.attachments) == 0 {
		return nil
	}
	if !a.conv.SupportsImages() {
		return errors.New("this model does not support image inputs; remove images or switch models")
	}
	_, err := coding.AttachmentFiles(a.host.Config.Home, request.attachments, a.host.Config.Images)
	return err
}

func (a *app) startGoalTurn(request goalRequest) {
	a.startTurn("/goal "+request.objective, request.objective, request.attachments, true, func(ctx context.Context, files []model.FilePart) (*core.Run, error) {
		run, err := a.conv.StartGoal(ctx, request.objective, files)
		if err != nil {
			return nil, fmt.Errorf("cannot start goal: %w", err)
		}
		return run, nil
	})
}

func (a *app) startPendingGoal() bool {
	request := a.pendingGoal
	a.pendingGoal = nil
	if request == nil {
		return false
	}
	draft := a.editor
	a.startGoalTurn(*request)
	if a.run != nil || draft.text != "" {
		// Keep newer composer text. A failed command is still in input history.
		a.editor = draft
		a.syncDraftImages()
	}
	return a.run != nil
}

func (a *app) continueGoal() {
	if a.mode == prompt.Plan {
		a.notice(errors.New("switch to Agent mode before continuing a goal"))
		return
	}
	a.startTurn("/continue", "", a.attachments, true, a.conv.ContinueGoal)
}

func (a *app) goalState() tool.GoalState {
	if a.conv == nil {
		return tool.GoalState{}
	}
	return a.conv.Goal.State()
}

func (a *app) resumeSavedGoal() {
	if a.resumeGoalOnAgent && a.mode != prompt.Plan && a.run == nil {
		a.resumeGoalOnAgent = false
		if a.goalState().Status == tool.GoalActive {
			a.startTurn("", "", nil, true, a.conv.ContinueGoal)
		}
	}
}

func (a *app) cancelTurn() {
	a.question = nil
	a.run.Cancel()
}

func (a *app) cancelGoal() {
	if a.goalState().Status == "" && a.pendingGoal == nil {
		a.notice(errors.New("no goal to cancel"))
		return
	}
	if err := a.conv.CancelGoal(); err != nil {
		a.notice(fmt.Errorf("cannot cancel goal: %w", err))
		return
	}
	a.pendingGoal = nil
	a.resumeGoalOnAgent = false
	if a.run != nil && a.runHasGoal {
		a.cancelTurn()
	}
	a.syncGoalMarkers()
}

func (a *app) persistGoalPause() {
	if err := a.conv.PauseGoal(); err != nil {
		a.notice(fmt.Errorf("cannot pause goal: %w", err))
	}
	a.syncGoalMarkers()
}

func (a *app) pauseGoal() {
	a.pendingGoal = nil
	if a.goalState().Status != tool.GoalActive {
		a.notice(errors.New("no active goal"))
		return
	}
	a.persistGoalPause()
	if a.run != nil && a.mode != prompt.Plan {
		a.cancelTurn()
	}
}

func (a *app) syncGoalMarkers() {
	for _, marker := range a.conv.Store.GoalMarkers() {
		if marker.AfterTurn > a.loadedTurns {
			break
		}
		if marker.Sequence > a.goalMarkerSequence {
			a.view.cell(marker.Cell)
			a.goalMarkerSequence = marker.Sequence
		}
	}
}

func (a *app) showRunGoalMarker(cell session.Cell) {
	if slices.Contains(a.runGoalMarkers, cell.Text) {
		return
	}
	a.flushStream()
	a.view.cell(cell)
	a.runGoalMarkers = append(a.runGoalMarkers, cell.Text)
}
