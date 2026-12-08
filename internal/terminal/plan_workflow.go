package terminal

import (
	"context"
	"errors"
	"slices"

	"clara/internal/session"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func (a *app) setPlanMode(enabled bool) {
	if err := a.conv.SetPlanMode(enabled); err != nil {
		a.notice(err)
		return
	}
	a.mode = prompt.Execute
	if enabled {
		a.mode = prompt.Plan
		if a.run == nil {
			a.confirmPendingPlan()
		}
	}
}

func (a *app) continuePlan() {
	plan := a.conv.Store.Meta().Plan
	if a.mode != prompt.Plan || plan == nil {
		a.notice(errors.New("turn on Plan mode and select an approved plan to continue"))
		return
	}
	a.startTurn("", "", nil, false, true, func(ctx context.Context, _ []model.FilePart) (*core.Run, error) {
		return a.conv.ResumePlan(ctx, plan.ID)
	})
}

func (a *app) cancelTurn() {
	a.question = nil
	a.run.Cancel()
}

func (a *app) pausePlan() {
	if err := a.conv.PausePlan(); err != nil {
		a.notice(errors.New("no active plan to pause"))
		return
	}
	a.question = nil
}

func (a *app) discardPlan() {
	meta := a.conv.Store.Meta()
	plan := meta.PendingPlan
	if plan == nil {
		plan = meta.Plan
	}
	if plan == nil {
		a.notice(errors.New("no plan to discard"))
		return
	}
	if err := a.conv.DiscardPlan(plan.ID); err != nil {
		a.notice(err)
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
