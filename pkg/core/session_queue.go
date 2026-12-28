package core

import (
	"context"
	"slices"

	"clara/pkg/util/errs"
)

// InputQueue is a snapshot of pending submissions and inputs returned by Stop.
// Entries are ordered by acceptance. Treat their contents as read-only.
type InputQueue struct {
	Version  uint64
	Pending  []QueuedInput
	Returned []QueuedInput
}

func (s *Session) InputQueue() InputQueue {
	s.mu.Lock()
	defer s.mu.Unlock()
	return InputQueue{s.state.QueueVersion, slices.Clone(s.state.Queued), slices.Clone(s.state.Returned)}
}

// Withdraw removes an undelivered input, or claims an input returned by Stop.
// A stale view or a competing delivery cannot claim the same input twice.
func (s *Session) Withdraw(ctx context.Context, id string, version uint64) (QueuedInput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || id == "" || version != s.state.QueueVersion {
		return QueuedInput{}, errs.ErrConflict
	}
	for _, queue := range []*[]QueuedInput{&s.state.Queued, &s.state.Returned} {
		for i, input := range *queue {
			if input.ID != id {
				continue
			}
			previous := s.state
			*queue = slices.Delete(slices.Clone(*queue), i, i+1)
			s.state.QueueVersion++
			if err := s.saveLocked(ctx); err != nil {
				s.state = previous
				return QueuedInput{}, err
			}
			return input, nil
		}
	}
	return QueuedInput{}, errs.ErrConflict
}
