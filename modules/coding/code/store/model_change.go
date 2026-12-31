package code

import (
	"slices"

	"clara/pkg/appwire"
	"clara/pkg/core"
)

func (m Meta) Selection() appwire.Selection {
	return appwire.Selection{
		Provider: m.Provider, Cloud: m.Cloud, Model: m.Model, RuntimeMode: m.RuntimeMode,
		Effort: m.Effort, PlanEffort: m.PlanEffort, PlanModelDefault: m.PlanModelDefault,
	}
}

func (s *Store) ModelChanges() []appwire.ModelChange {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.data.ModelChanges)
}

func (s *Store) ModelChangeForRun(runID string) (appwire.ModelChange, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changes := s.data.ModelChanges
	if len(changes) == 0 {
		return appwire.ModelChange{}, false
	}
	latest := changes[len(changes)-1]
	return latest, latest.TurnID == runID
}

func (d *sessionData) recordSentSelection() {
	previous, current := d.LastSent, d.Meta.Selection()
	d.LastSent = current
	if previous.Model == "" || previous == current {
		return
	}
	after := len(d.Turns)
	d.ModelChanges = append(d.ModelChanges, appwire.ModelChange{
		TurnID: d.Active.ID, AfterTurn: after, AfterFork: d.Meta.ForkPoint != nil && d.Meta.ForkPoint.AfterTurn == after,
		Previous: previous, Current: current,
	})
}

// Older sessions recorded every picker adjustment, including unsent ones at the end.
func sentModelChanges(changes []appwire.ModelChange, count int) []appwire.ModelChange {
	result := changes[:0]
	for _, change := range changes {
		change.Previous.RuntimeMode = core.NormalizeRuntime(change.Previous.RuntimeMode)
		change.Current.RuntimeMode = core.NormalizeRuntime(change.Current.RuntimeMode)
		if change.TurnID == "" && (change.AfterTurn == 0 || change.AfterTurn >= count) {
			continue
		}
		if n := len(result); n > 0 && result[n-1].AfterTurn == change.AfterTurn {
			change.Previous = result[n-1].Previous
			result = result[:n-1]
		}
		if change.Previous != change.Current {
			result = append(result, change)
		}
	}
	return result
}
