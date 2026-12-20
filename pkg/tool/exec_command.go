package tool

import (
	"clara/pkg/util/errs"
	"clara/pkg/util/id"
	"context"
	"errors"
	"fmt"
	"time"
)

func (s *Commands) ExecCommand() Tool {
	type input struct {
		Command        string `json:"command" description:"shell command"`
		Workdir        string `json:"workdir,omitempty" description:"working directory"`
		TimeoutSeconds int    `json:"timeout_seconds,omitempty" description:"total runtime limit in seconds; default 600, maximum 86400"`
		YieldTimeMS    int    `json:"yield_time_ms,omitempty" description:"wait in milliseconds before returning a session_id; default 5000, maximum 30000"`
		TTY            bool   `json:"tty,omitempty" description:"request a terminal"`
	}
	tool := Func(Definition{
		Name: "exec_command",
		Description: "Run a shell command. A command still running after yield_time_ms returns a session_id. " +
			"Use write_stdin to read more output, send input, or wait.",
		Effects: []Effect{EffectExecute}, Timeout: 10 * time.Minute,
	}, func(ctx context.Context, in input) (Result, error) {
		if s.Runner == nil {
			return Result{}, errs.ErrUnsupported
		}
		timeout := time.Duration(in.TimeoutSeconds) * time.Second
		noTimeout := s.NoDefaultTimeout && in.TimeoutSeconds == 0
		if in.TimeoutSeconds < 0 || in.TimeoutSeconds > 86400 {
			return ErrorResult("timeout_seconds must be between 1 and 86400 or omitted"), nil
		}
		if in.TimeoutSeconds == 0 {
			timeout = 10 * time.Minute
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return Result{}, errs.ErrConflict
		}
		if len(s.sessions)+s.starting >= 32 {
			s.mu.Unlock()
			return Result{}, errs.New(errs.CodeLimit, "too many active commands")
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
		process, err := s.Runner.Start(processCtx, Spec{
			Command: in.Command, Workdir: in.Workdir, Timeout: timeout, NoTimeout: noTimeout, TTY: in.TTY, MaxOutput: s.BufferBytes,
		})
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		poll, err := process.Poll(ctx, commandWait(in.YieldTimeMS, 5*time.Second))
		if err != nil || !poll.Running {
			err = errors.Join(err, process.Close())
			if ctx.Err() != nil {
				return Result{}, errors.Join(ctx.Err(), err)
			}
			return pollResult("", poll, err), nil
		}
		if !stop() || processCtx.Err() != nil {
			return Result{}, errors.Join(ctx.Err(), processCtx.Err(), process.Close())
		}
		sessionID := id.New("exec")
		s.mu.Lock()
		if s.closed || lifetime.Err() != nil {
			s.mu.Unlock()
			return Result{}, errors.Join(errs.ErrConflict, lifetime.Err(), process.Close())
		}
		owned := &ownedProcess{Process: process, cancel: cancel}
		s.sessions[sessionID] = owned
		s.register(sessionID, in.Command, in.Workdir, owned, poll)
		s.mu.Unlock()
		keep = true
		_ = s.Refresh(context.WithoutCancel(ctx))
		return s.result(pollResult(fmt.Sprintf("session_id: %s\n", sessionID), poll, nil), sessionID), nil
	})
	if s.NoDefaultTimeout {
		value := tool.(*optionalTool)
		description := "optional total runtime limit in seconds, up to 86400; omission means no total deadline in this host"
		value.info.Parameters["timeout_seconds"].(map[string]any)["description"] = description
		value.info.InputSchema["properties"].(map[string]any)["timeout_seconds"].(map[string]any)["description"] = description
		value.info.Description += " Omitted timeout_seconds sets no total deadline in this host."
	}
	return tool
}

func commandWait(milliseconds int, fallback time.Duration) time.Duration {
	if milliseconds <= 0 {
		return fallback
	}
	return time.Duration(min(milliseconds, 30_000)) * time.Millisecond
}
