package code

import (
	"slices"

	"clara/pkg/appwire"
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

func (s *Store) ModelChangeSince(previous appwire.Selection) (appwire.ModelChange, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changes := s.data.ModelChanges
	if len(changes) == 0 {
		return appwire.ModelChange{}, false
	}
	latest := changes[len(changes)-1]
	return latest, latest.Previous == previous && latest.Current == s.data.Meta.Selection()
}

func (s *Store) commitSelection(next sessionData) error {
	previous, current := s.data.Meta.Selection(), next.Meta.Selection()
	if previous != current && previous.Model != "" {
		after := len(next.Turns)
		next.ModelChanges = append(next.ModelChanges, appwire.ModelChange{
			AfterTurn: after, AfterFork: next.Meta.ForkPoint != nil && next.Meta.ForkPoint.AfterTurn == after,
			Previous: previous, Current: current,
		})
	}
	return s.commit(next)
}
