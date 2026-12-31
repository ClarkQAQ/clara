package code

import (
	"context"
	"errors"
	"slices"
	"strings"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/goal"
	"clara/pkg/util/errs"
)

const (
	GoalUpdatedKind      = "goal.updated"
	GoalContinuationKind = model.MessageKindInternalTurn
)

// GoalMarker is a recorded goal transition between visible turns.
type GoalMarker struct {
	Sequence  uint64
	AfterTurn int
	AfterFork bool `json:",omitempty"`
	Cell      Cell
}

func (s *Store) GoalState() goal.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Goal
}

func (s *Store) GoalMarkers() []GoalMarker {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.data.GoalMarkers)
}

// SaveGoal checkpoints the goal and its visible status transition together.
func (s *Store) SaveGoal(state goal.State) (_ Cell, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	first := s.db == nil
	if first && (!s.draft || next.Meta.ID == "") {
		return Cell{}, errs.ErrConflict
	}
	if state == next.Goal {
		return Cell{}, nil
	}
	ctx := core.WithToolLimits(context.Background(), core.ToolLimits{PersistTimeout: s.persistTimeout})
	ctx, cancel := context.WithTimeout(ctx, s.persistTimeout)
	defer cancel()
	if first {
		if err := s.openWriter(ctx, next.Meta.ID); err != nil {
			return Cell{}, err
		}
		defer func() {
			if err != nil {
				err = errors.Join(err, s.closeLocked())
			}
		}()
	}
	cell := goalTransition(next.Goal, state)
	next.Goal = state
	if next.Meta.FirstPrompt == "" {
		next.Meta.FirstPrompt = excerpt(strings.Join(strings.Fields(state.Objective), " "), 240)
	}
	if cell.Kind != "" {
		cell = next.recordGoalTransition(cell)
	}
	if err := s.saveCheckpoint(ctx, next, first, turnChanges{}); err != nil {
		return Cell{}, err
	}
	return cell, nil
}

func (d *sessionData) recordGoalTransition(cell Cell) Cell {
	after := len(d.Turns)
	if d.Active != nil {
		turn := *d.Active
		turn.Cells = slices.Clone(turn.Cells)
		turn.append(cell.Kind, cell.Text)
		d.Active = &turn
		return cell
	}
	markers := d.GoalMarkers
	sequence := uint64(1)
	if len(markers) > 0 {
		sequence = markers[len(markers)-1].Sequence + 1
	}
	d.GoalMarkers = append(markers, GoalMarker{
		Sequence: sequence, AfterTurn: after, Cell: cell,
		AfterFork: d.Meta.ForkPoint != nil && d.Meta.ForkPoint.AfterTurn == after,
	})
	return cell
}

func goalTransition(previous, state goal.State) Cell {
	if state.Status == previous.Status && state.Objective == previous.Objective {
		return Cell{}
	}
	var words, detail string
	switch state.Status {
	case goal.Active:
		switch previous.Status {
		case goal.Paused, goal.Blocked:
			if previous.Objective == state.Objective {
				words = "Goal resumed"
			} else {
				words = "Goal replaced"
			}
		case goal.Active:
			words = "Goal replaced"
		default:
			words = "Goal started"
		}
	case goal.Paused:
		words = "Goal paused"
	case goal.Completed:
		words, detail = "Goal completed", state.Summary
	case goal.Blocked:
		words, detail = "Goal blocked", state.Blocker
	case goal.Exhausted:
		words = "Goal budget exhausted"
	case "":
		switch previous.Status {
		case goal.Completed, goal.Exhausted:
			words = "Goal cleared"
		default:
			words = "Goal cancelled"
		}
	default:
		return Cell{}
	}
	if detail != "" {
		words += " · " + detail
	}
	return Cell{Kind: GoalUpdatedKind, Text: words}
}
