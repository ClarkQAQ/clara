package subagent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/files"
	"clara/pkg/tool/shell"
)

// Only the worker produces steps. Other tasks can deliver messages concurrently.
type taskTrace struct {
	lifetime   context.Context
	send       func(context.Context, Event) error
	identity   Event
	round      atomic.Int64
	step       int
	lastFollow string
	verifier   bool
	pending    strings.Builder
	published  time.Time
	changes    files.Changes
}

func newTaskTrace(ctx context.Context, send func(context.Context, Event) error, info Info, from string) *taskTrace {
	if send == nil {
		return nil
	}
	label := info.DisplayName
	if label == "" {
		label = strings.ReplaceAll(info.Name, "_", " ")
	}
	return &taskTrace{lifetime: ctx, send: send, identity: Event{
		ID: info.ID, Name: label, Path: info.Path, Role: info.Role, From: from,
	}}
}

// Summary keeps payloads out of the parent timeline and its replay buffer.
func (e Event) Summary() (Event, bool) {
	switch e.Kind {
	case "started", "followup", "message", "reply", "completed", "cancelled", "failed":
		e.Text, e.Change, e.Truncated = "", nil, false
		return e, true
	}
	return Event{}, false
}

func (t *taskTrace) emit(e Event) error {
	e.At, e.Round = time.Now().UnixMilli(), t.round.Load()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.lifetime), core.ToolLimitsFrom(t.lifetime).PersistTimeout)
	defer cancel()
	return t.send(ctx, e)
}

func (t *taskTrace) message(kind, from, text string, queued bool) error {
	if t == nil {
		return nil
	}
	e := t.identity
	e.Kind, e.From, e.Text, e.Queued = kind, from, text, queued
	return t.emit(e)
}

func (t *taskTrace) begin(kind, text string) error {
	if t == nil {
		return nil
	}
	t.round.Add(1)
	t.step = 0
	t.reset()
	return t.message(kind, t.identity.From, text, false)
}

func (t *taskTrace) prepare(step core.PrepareStepFunctionOptions) error {
	if step.RecoverContext {
		return nil
	}
	// FollowUp queues a new round on the same run. Start it only on delivery.
	if step.StepNumber > 0 {
		var follow []string
		var newest string
		for i := len(step.Messages) - 1; i >= 0; i-- {
			m := step.Messages[i]
			if m.Role != model.MessageRoleUser || m.Metadata == nil {
				break
			}
			if m.Metadata.Kind != "followup" {
				continue
			}
			if m.Metadata.TurnID == t.lastFollow {
				break
			}
			if newest == "" {
				newest = m.Metadata.TurnID
			}
			for _, p := range m.Content {
				if text, ok := model.AsMessagePart[model.TextPart](p); ok {
					follow = append(follow, text.Text)
				}
			}
		}
		if len(follow) > 0 {
			t.lastFollow = newest
			if err := t.flushFiles(); err != nil {
				return err
			}
			slices.Reverse(follow)
			if err := t.begin("round", strings.Join(follow, "\n\n")); err != nil {
				return err
			}
		}
	}
	t.step++
	t.reset()
	return nil
}

func (t *taskTrace) record(kind, text, tool, callID string) error {
	e := t.identity
	e.Kind, e.Text, e.Tool, e.CallID, e.Step = kind, text, tool, callID, t.step
	return t.emit(e)
}

func (s *Scope) ReportCompaction(active bool) {
	if s != nil && s.trace != nil {
		s.trace.activity("context.compact", active)
	}
}

func (t *taskTrace) activity(kind string, active bool) {
	if !active {
		kind += "_end"
	}
	_ = t.record(kind, "", "", "")
}

func (t *taskTrace) observeRetries(call *core.AgentStreamCall, limit int) {
	onRetry := call.OnRetry
	attempt := 0
	waiting := false
	call.OnStepStart = func(int) error {
		attempt = 0
		return nil
	}
	call.OnRetry = func(err *core.ProviderError, delay time.Duration) {
		if onRetry != nil {
			onRetry(err, delay)
		}
		attempt++
		waiting = true
		body, _ := json.Marshal(map[string]int64{"attempt": int64(attempt), "limit": int64(limit), "delay_ms": delay.Milliseconds()})
		_ = t.record("model.retry", string(body), "", "")
	}
	call.OnChunk = func(part model.StreamPart) error {
		if waiting && part.Type != model.StreamPartTypeWarnings && part.Type != model.StreamPartTypeError {
			waiting = false
			_ = t.record("model.retry_end", "", "", "")
		}
		return nil
	}
}

func (t *taskTrace) reset() {
	t.pending.Reset()
	t.published = time.Time{}
}

func (t *taskTrace) delta(text string) error {
	t.pending.WriteString(text)
	if time.Since(t.published) < 120*time.Millisecond && t.pending.Len() < 8192 {
		return nil
	}
	part := t.pending.String()
	t.pending.Reset()
	t.published = time.Now()
	return t.record("delta", part, "", "")
}

func (t *taskTrace) flushFiles() error {
	for _, change := range t.changes.Take() {
		e := t.identity
		e.Kind, e.Change = "file", &change
		if err := t.emit(e); err != nil {
			return err
		}
	}
	return nil
}

func (t *taskTrace) finish(kind, text string) error {
	if t == nil {
		return nil
	}
	var err error
	if kind != "completed" && t.pending.Len() > 0 {
		err = t.record("delta", t.pending.String(), "", "")
	}
	return errors.Join(err, t.flushFiles(), t.record(kind, text, "", ""))
}

func (s *Scope) observe(call *core.AgentStreamCall) {
	t := s.trace
	if t != nil {
		if !t.verifier {
			call.OnTextPreview = func(delta string) error {
				s.manager.mu.Lock()
				waiting := len(s.mail) > 0 || s.runningLocked()
				s.manager.mu.Unlock()
				if waiting {
					return nil
				}
				return t.delta(delta)
			}
			call.OnTextDelta = func(_, delta string) error {
				if call.BeforeFinish != nil {
					return nil
				}
				return t.delta(delta)
			}
			call.OnStreamReset = func() error {
				t.reset()
				return t.record("reset", "", "", "")
			}
		}
		call.OnToolCall = func(c core.ToolCallContent) error {
			e := t.identity
			e.Kind, e.Text, e.Tool, e.CallID, e.Step = "tool", c.Input, c.ToolName, c.ToolCallID, t.step
			e.ToolScriptID, e.ParentCallID = c.ScriptID, c.ParentToolCallID
			return t.emit(e)
		}
		call.OnToolOutput = func(id string, offset int64, text string) error {
			e := t.identity
			e.Kind, e.Text, e.Tool, e.CallID, e.Step, e.Offset = "tool.output", text, "shell", id, t.step, offset
			return t.emit(e)
		}
		call.OnToolResult = func(r core.ToolResultContent) error {
			kind, text := "result", ""
			if out, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](r.Result); ok {
				text = out.Text
			}
			if out, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](r.Result); ok && out.Error != nil {
				kind, text = "error", out.Error.Error()
			}
			e := t.identity
			e.Kind, e.Text, e.Tool, e.CallID, e.Step = kind, text, r.ToolName, r.ToolCallID, t.step
			e.ShellOutput = shell.OutputDetails(r.ClientMetadata)
			return t.emit(e)
		}
	}
	call.OnStepFinish = func(step core.StepResult) error {
		if s.options.Usage != nil {
			if err := s.options.Usage(s.lifetime, step.Usage); err != nil {
				return err
			}
		}
		if t == nil || t.verifier {
			return nil
		}
		for _, r := range step.Content.Reasoning() {
			if summary := strings.Join(r.ProviderMetadata.ReasoningSummary, "\n"); summary != "" {
				if err := t.record("reasoning", summary, "", ""); err != nil {
					return err
				}
			}
		}
		var text strings.Builder
		for _, part := range step.Content {
			if p, ok := model.AsContentType[model.TextContent](part); ok {
				text.WriteString(p.Text)
			}
		}
		kind := "progress"
		if step.FinishReason == model.FinishReasonStop {
			kind = "answer"
		}
		streamed := !t.published.IsZero()
		t.reset()
		if text.Len() == 0 && !streamed {
			return nil
		}
		return t.record(kind, text.String(), "", "")
	}
}
