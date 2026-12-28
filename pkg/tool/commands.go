package tool

import (
	"context"
	"errors"
	"time"

	"clara/pkg/core"
	"clara/pkg/util/errs"
	"clara/pkg/util/id"
)

// CommandOutput pairs the newly consumed output with the detached process's
// latest snapshot. Terminal.ID is empty when Start finishes synchronously.
type CommandOutput struct {
	Result
	Terminal TerminalInfo
}

func commandOutput(ctx context.Context, result Result, info TerminalInfo) CommandOutput {
	if core.ToolLimitsFrom(ctx).Store != nil {
		result = core.PageToolResult(ctx, result)
	}
	return CommandOutput{Result: result, Terminal: info}
}

func commandWait(wait, fallback time.Duration) time.Duration {
	if wait <= 0 {
		return fallback
	}
	return min(wait, 30*time.Second)
}

// Start waits up to 30 seconds (5 seconds by default) before detaching.
// The process then follows Commands.Context or lives until completion or Close.
func (s *Commands) Start(ctx context.Context, spec Spec, wait time.Duration) (CommandOutput, error) {
	if err := ctx.Err(); err != nil {
		return CommandOutput{}, err
	}
	if s.Runner == nil {
		return CommandOutput{}, errs.ErrUnsupported
	}
	if spec.Timeout < 0 || spec.Timeout > 24*time.Hour {
		return commandOutput(ctx, ErrorResult("timeout must be between zero and 24 hours"), TerminalInfo{}), nil
	}
	if spec.Timeout == 0 {
		spec.Timeout = 10 * time.Minute
		spec.NoTimeout = spec.NoTimeout || s.NoDefaultTimeout
	}
	if spec.MaxOutput == 0 {
		spec.MaxOutput = s.BufferBytes
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return CommandOutput{}, errs.ErrConflict
	}
	if len(s.sessions)+s.starting >= 32 {
		s.mu.Unlock()
		return CommandOutput{}, errs.New(errs.CodeLimit, "too many active commands")
	}
	s.starting++
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.starting--; s.mu.Unlock() }()

	lifetime := s.Context
	if lifetime == nil {
		lifetime = context.WithoutCancel(ctx)
	}
	processCtx, cancel := context.WithCancel(lifetime)
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	keep := false
	defer func() {
		if !keep {
			cancel()
		}
	}()
	process, err := s.Runner.Start(processCtx, spec)
	if err != nil {
		return commandOutput(ctx, ErrorResult(err.Error()), TerminalInfo{}), nil
	}
	poll, err := process.Poll(ctx, commandWait(wait, 5*time.Second))
	if err != nil || !poll.Running {
		err = errors.Join(err, process.Close())
		if ctx.Err() != nil {
			return CommandOutput{}, errors.Join(ctx.Err(), err)
		}
		return commandOutput(ctx, pollResult("", poll, err), TerminalInfo{}), nil
	}
	if !stop() || processCtx.Err() != nil {
		return CommandOutput{}, errors.Join(ctx.Err(), processCtx.Err(), process.Close())
	}
	sessionID := id.New("exec")
	s.mu.Lock()
	if s.closed || lifetime.Err() != nil {
		s.mu.Unlock()
		return CommandOutput{}, errors.Join(errs.ErrConflict, lifetime.Err(), process.Close())
	}
	owned := &ownedProcess{Process: process, cancel: cancel}
	s.sessions[sessionID] = owned
	s.register(sessionID, spec.Command, spec.Workdir, owned, poll)
	s.mu.Unlock()
	keep = true
	_ = s.Refresh(context.WithoutCancel(ctx))
	info, _ := s.terminal(sessionID)
	return commandOutput(ctx, pollResult("", poll, nil), info), nil
}

// Poll sends optional input and consumes the next output. Waits default to
// 10 seconds and are capped at 30 seconds. Canceling a wait leaves the process
// running. Use Stop to terminate it.
func (s *Commands) Poll(ctx context.Context, sessionID, input string, wait time.Duration) (CommandOutput, error) {
	if err := ctx.Err(); err != nil {
		return CommandOutput{}, err
	}
	s.mu.Lock()
	process := s.sessions[sessionID]
	s.mu.Unlock()
	if process == nil {
		info, completed := s.takeCompleted(sessionID)
		if completed == nil {
			return commandOutput(ctx, ErrorResult("unknown or completed command session"), TerminalInfo{}), nil
		}
		// Completed processes retain their unread capture cursor until collected.
		poll, err := completed.Poll(context.Background(), time.Nanosecond)
		return commandOutput(ctx, completedResult(info, poll, err), info), nil
	}
	if input != "" {
		if err := process.Write(ctx, input); err != nil {
			if ctx.Err() != nil {
				return CommandOutput{}, ctx.Err()
			}
			info, _ := s.terminal(sessionID)
			return commandOutput(ctx, ErrorResult(err.Error()), info), nil
		}
	}
	poll, err := process.Poll(ctx, commandWait(wait, 10*time.Second))
	if ctx.Err() != nil {
		return CommandOutput{}, ctx.Err()
	}
	if snapshot, ok := snapshotProcess(process); ok {
		current, snapshotErr := snapshot.Snapshot(ctx)
		s.update(sessionID, current, snapshotErr, false)
	} else {
		s.update(sessionID, poll, err, false)
	}
	info, _ := s.terminal(sessionID)
	if info.Status == "stopped" || err != nil || !poll.Running {
		if info.Status != "stopped" {
			err = errors.Join(err, process.Close())
		}
		s.takeCompleted(sessionID)
		return commandOutput(ctx, completedResult(info, poll, err), info), nil
	}
	return commandOutput(ctx, pollResult("session still running\n", poll, nil), info), nil
}

func completedResult(info TerminalInfo, poll Poll, err error) Result {
	if info.Status == "stopped" {
		result := pollResult("Command stopped\n", poll, nil)
		result.IsError = false
		return result
	}
	return pollResult("session completed\n", poll, err)
}
