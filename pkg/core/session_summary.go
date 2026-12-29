package core

import (
	"bytes"
	"context"
	"encoding/json"
)

// SummaryWorker belongs to a session across foreground runs. Close cancels
// outstanding work without waiting for a model or taking the session lock.
type SummaryWorker interface {
	// FillReady merges a result that finished after the foreground encoded
	// its checkpoint. It runs under the session lock and must never wait.
	FillReady(json.RawMessage) json.RawMessage
	Close()
}

// SaveSummary updates only the host-owned window if it still expects this
// result. Returning nil from update leaves the checkpoint unchanged.
type SaveSummary func(context.Context, func(json.RawMessage) json.RawMessage) error

// SessionSummary returns the worker for this session, or nil outside a session.
func (step PrepareStepFunctionOptions) SessionSummary(start func(string, SaveSummary) SummaryWorker) SummaryWorker {
	s := step.session
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if s.summary == nil {
		s.summary = start(s.state.ID, s.saveSummary)
	}
	return s.summary
}

func (s *Session) cancelSummaryLocked() {
	if s.summary != nil {
		s.summary.Close()
		s.summary = nil
	}
}

func (s *Session) saveSummary(ctx context.Context, update func(json.RawMessage) json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || ctx.Err() != nil {
		return context.Canceled
	}
	return s.saveSummaryLocked(ctx, update(s.state.ContextState))
}

func (s *Session) saveSummaryLocked(ctx context.Context, state json.RawMessage) error {
	previous := s.state.ContextState
	if state == nil || bytes.Equal(previous, state) {
		return nil
	}
	s.state.ContextState = state
	if err := s.saveLocked(ctx); err != nil {
		s.state.ContextState = previous
		return err
	}
	return nil
}
