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

// SteerQueued promotes one undelivered entry without removing it from durable
// storage first. A competing model step or queue edit invalidates the version.
func (s *Session) SteerQueued(ctx context.Context, id string, version uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.active == nil || s.active.sealed || s.state.QueueVersion != version {
		return errs.ErrConflict
	}
	previous := s.state
	changed := false
	for _, returned := range []bool{false, true} {
		items := s.state.Queued
		if returned {
			items = s.state.Returned
		}
		for i, input := range items {
			if input.ID != id {
				continue
			}
			input.FollowUp = false
			if input.Message.Metadata != nil {
				md := *input.Message.Metadata
				md.Kind, md.TurnID = "steering", s.active.ID
				input.Message.Metadata = &md
			}
			if returned {
				s.state.Returned = slices.Delete(slices.Clone(items), i, i+1)
				s.state.Queued = append(slices.Clone(s.state.Queued), input)
			} else {
				s.state.Queued = slices.Clone(items)
				s.state.Queued[i] = input
			}
			changed = true
			break
		}
		if changed {
			break
		}
	}
	if !changed {
		return errs.ErrConflict
	}
	s.state.QueueVersion++
	if err := s.saveLocked(ctx); err != nil {
		s.state = previous
		return err
	}
	select {
	case s.active.wake <- struct{}{}:
	default:
	}
	return nil
}

type returnedBatch struct {
	id      string
	version uint64
}

// StartReturned starts a fresh turn with a stopped queue, or one returned
// input. The new run and removal from the returned queue share one checkpoint.
func (s *Session) StartReturned(ctx context.Context, call AgentStreamCall, id string, version uint64) (*Run, error) {
	q := s.InputQueue()
	if q.Version != version {
		return nil, errs.ErrConflict
	}
	for _, input := range q.Returned {
		if id == "" || input.ID == id {
			call.Messages = append(call.Messages, input.Message)
		}
	}
	if len(call.Messages) == 0 {
		return nil, errs.ErrConflict
	}
	return s.start(ctx, call, &returnedBatch{id, version})
}
