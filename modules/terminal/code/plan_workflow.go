package terminal

import (
	"context"
	"errors"
	"slices"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/util/errs"
)

func (a *app) syncPlanMode(meta session.Meta) {
	a.mode = prompt.Execute
	if meta.PlanMode != nil && *meta.PlanMode {
		a.mode = prompt.Plan
	}
}

func (a *app) setPlanMode(enabled bool) {
	if err := a.conv.SetPlanMode(enabled); err != nil {
		a.notice(err)
		return
	}
	a.clearSuggestion()
	a.syncPlanMode(a.conv.Store.Meta())
	if enabled && a.run == nil {
		a.confirmPendingPlan()
	}
}

func (a *app) proposePlan() {
	document, err := a.conv.Store.ProposePlan(a.ctx)
	if err != nil {
		if errors.Is(err, errs.ErrConflict) {
			err = errors.New("no completed Plan mode reply available to convert")
		}
		a.notice(err)
		return
	}
	a.clearSuggestion()
	for i, cell := range slices.Backward(a.view.history) {
		if cell.Kind == "assistant" {
			a.view.history[i].Kind = session.ProposedPlanKind
			a.reflow = true
			break
		}
	}
	a.confirmPlan(document)
}

func (a *app) continuePlan(allowPersistent bool) {
	meta := a.conv.Store.Meta()
	if meta.PendingPlan != nil {
		a.notice(errors.New("approve or discard the pending proposal before continuing"))
		return
	}
	plan := meta.Plan
	if !plan.Unfinished() {
		if allowPersistent && a.mode == prompt.Execute && meta.RuntimeMode == core.Persistent {
			a.start("Continue the unfinished task from this session. Check the previous progress and verify the result.")
		} else {
			a.notice(errors.New("no approved plan to continue"))
		}
		return
	}
	a.startTurn(nil, "", false, true, func(ctx context.Context) (*core.Run, error) {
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
