package prompt

import (
	"context"
	"encoding/json"
	"sync/atomic"

	"clara/pkg/core"
	"clara/pkg/model"
)

// BackgroundSummary owns one speculative summary across sequential preparations.
// A zero value follows the caller's context. A conversation owner must call Close.
type BackgroundSummary struct {
	current atomic.Pointer[SummaryCandidate]
	closed  atomic.Bool
	session string
	save    core.SaveSummary
}

// ConversationBackground keeps speculation alive after the foreground run
// returns. The owner serializes updates with its own checkpoint writer.
func ConversationBackground(id string, save core.SaveSummary) *BackgroundSummary {
	return &BackgroundSummary{session: id, save: save}
}

// SessionBackground shares work across runs even if each run creates a new hook.
func SessionBackground(step core.PrepareStepFunctionOptions, fallback *BackgroundSummary) *BackgroundSummary {
	worker := step.SessionSummary(func(id string, save core.SaveSummary) core.SummaryWorker {
		return ConversationBackground(id, save)
	})
	if b, ok := worker.(*BackgroundSummary); ok {
		return b
	}
	return fallback
}

func (b *BackgroundSummary) Close() {
	if b.session != "" {
		b.closed.Store(true)
	}
	b.discard()
}

func (b *BackgroundSummary) discard() {
	if p := b.current.Swap(nil); p != nil {
		p.Cancel()
	}
}

// Done is nil when no background work is outstanding. It includes persistence.
func (b *BackgroundSummary) Done() <-chan struct{} {
	if p := b.current.Load(); p != nil {
		return p.finished
	}
	return nil
}

// take never waits for generation. Blocking requests supersede unfinished work.
func (b *BackgroundSummary) take(blocking bool, scope SummaryScope, policy CompactionPolicy, end int) *SummaryCandidate {
	p := b.current.Load()
	if p == nil {
		return nil
	}
	if p.scope != scope || p.policy != policy || p.end > end {
		b.discard()
		return nil
	}
	select {
	case <-p.ready:
		if b.current.CompareAndSwap(p, nil) {
			return p
		}
	case <-p.canceled:
		b.discard()
	default:
		if blocking {
			b.discard()
		}
	}
	return nil
}

func (c Compactor) speculate(ctx context.Context, m model.LanguageModel, system string, history []model.Message, cut int) error {
	b := c.Background
	if b.current.Load() != nil {
		return nil
	}
	c.PendingFrom = &cut
	if b.session != "" {
		ctx = context.WithoutCancel(ctx)
	}
	// A speculative snapshot failure must not fail the foreground request.
	_, _ = c.startSummary(ctx, m, system, history, b)
	return ctx.Err()
}

// A pending marker is committed with the request. A late worker can fill just
// its own marker. Rewind, replacement or adoption invalidates that marker.
type savedSummary struct {
	End      int
	Identity string
	Text     string
}

func (p *SummaryCandidate) update(raw json.RawMessage) json.RawMessage {
	w, err := LoadWindow(raw)
	if err != nil || w.Summary == nil || w.Summary.Identity != p.identity || w.Summary.End != p.end || w.Summary.Text != "" || p.outcome.Load() != summaryPending {
		return nil
	}
	if p.err == nil {
		w.Summary.Text = p.summary
	} else {
		w.Summary = nil
	}
	data, err := w.Marshal()
	if err != nil {
		return nil
	}
	return data
}

// Checkpoint includes any ready result without waiting on the worker.
func (c Compactor) Checkpoint(w Window) (json.RawMessage, error) {
	w.Summary = nil
	if c.Background != nil {
		if p := c.Background.current.Load(); p != nil && p.outcome.Load() == summaryPending {
			s := &savedSummary{End: p.end, Identity: p.identity}
			select {
			case <-p.ready:
				if p.err == nil {
					s.Text = p.summary
					w.Summary = s
				}
			default:
				if c.Background.session != "" {
					w.Summary = s
				}
			}
		}
	}
	return w.Marshal()
}

func (c Compactor) UsageRecorder(w Window) func(model.Usage) (json.RawMessage, error) {
	// Do not retain the host's assembled messages or projection callbacks.
	checkpoint := Compactor{Background: c.Background}
	return func(usage model.Usage) (json.RawMessage, error) {
		w.RecordUsage(usage)
		return checkpoint.Checkpoint(w)
	}
}

// RestoreSummary offers a completed candidate at the next preparation, even
// after a restart. Never supersede in-flight work or manual compaction.
func (c *Compactor) RestoreSummary(w Window) {
	s := w.Summary
	if c.Background == nil || c.Background.closed.Load() || c.Force || s == nil || s.End <= 0 || s.End > w.MessageCount || s.Identity == "" {
		return
	}
	if s.Text == "" {
		c.interrupted = s
		return
	}
	ready := make(chan struct{})
	close(ready)
	c.Background.current.CompareAndSwap(nil, &SummaryCandidate{
		end: s.End, identity: s.Identity, summary: s.Text, scope: c.Scope, policy: c.policy(),
		ready: ready, finished: ready, cancel: func() {},
	})
}

func (b *BackgroundSummary) ready() *SummaryCandidate {
	if p := b.current.Load(); p != nil {
		select {
		case <-p.ready:
			return p
		default:
		}
	}
	return nil
}

// FillReady closes the race between encoding a pending marker and saving it.
func (b *BackgroundSummary) FillReady(raw json.RawMessage) json.RawMessage {
	if p := b.ready(); p != nil {
		if updated := p.update(raw); updated != nil {
			return updated
		}
	}
	return raw
}

// SaveReady offers a completed result to a host whose foreground writer has
// just released its checkpoint. It never replaces a different request.
func (b *BackgroundSummary) SaveReady(ctx context.Context, save core.SaveSummary) error {
	if p := b.ready(); p != nil {
		return save(ctx, p.update)
	}
	return nil
}
