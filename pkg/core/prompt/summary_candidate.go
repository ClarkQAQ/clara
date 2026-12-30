package prompt

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"

	"clara/pkg/core"
	"clara/pkg/model"
)

// SummaryScope identifies the host's conversation, branch generation and
// source revision. A branch generation changes on rollback, even if the same
// transcript is subsequently restored.
type SummaryScope struct {
	Conversation string
	Branch       string
	Source       string
}

// SummaryCandidate is a single-use handoff for an immutable completed prefix.
// It owns a model-visible snapshot, never a live session or mutable window.
type SummaryCandidate struct {
	end      int
	scope    SummaryScope
	policy   CompactionPolicy
	identity string
	ready    chan struct{}
	finished chan struct{}
	cancel   context.CancelFunc
	canceled <-chan struct{}
	consumed atomic.Bool
	outcome  atomic.Uint32
	summary  string
	err      error
	usage    model.Usage
}

const (
	summaryPending uint32 = iota
	summaryCanceled
	summaryApplied
)

func (p *SummaryCandidate) Done() <-chan struct{} { return p.ready }
func (p *SummaryCandidate) Cancel() {
	p.outcome.CompareAndSwap(summaryPending, summaryCanceled)
	p.cancel()
}
func (p *SummaryCandidate) Applied() bool { return p.outcome.Load() == summaryApplied }

func (p *SummaryCandidate) apply() bool {
	select {
	case <-p.canceled:
		return false
	default:
		return p.outcome.CompareAndSwap(summaryPending, summaryApplied)
	}
}

// Result waits for the summary, never for a foreground Fit. Provider cache
// figures remain unavailable unless the provider actually reported them.
func (p *SummaryCandidate) Result() (model.Usage, error) {
	<-p.ready
	return p.usage, p.err
}

type summaryUsageModel struct {
	model.LanguageModel
	candidate *SummaryCandidate
}

func (m summaryUsageModel) Generate(ctx context.Context, call model.Call) (*model.Response, error) {
	result, err := m.LanguageModel.Generate(ctx, call)
	if result != nil {
		u := &m.candidate.usage
		u.InputTokens += result.Usage.InputTokens
		u.OutputTokens += result.Usage.OutputTokens
		u.ReasoningTokens += result.Usage.ReasoningTokens
		u.TotalTokens += result.Usage.TotalTokens
		u.CacheReadTokens += result.Usage.CacheReadTokens
		u.CacheReadReported = u.CacheReadReported || result.Usage.CacheReadReported
	}
	return result, err
}

func (c Compactor) summarySnapshot(m model.LanguageModel, system string, history []model.Message) (string, []model.Message, error) {
	if m == nil || c.Scope.Conversation == "" || c.Scope.Branch == "" || c.Scope.Source == "" {
		return "", nil, errors.New("background summary needs a model, conversation, branch and source")
	}
	if len(history) == 0 || !completeTools(history) {
		return "", nil, errors.New("background summary needs a complete nonempty prefix")
	}
	prefix, err := fingerprint(history)
	if err != nil {
		return "", nil, err
	}
	transcript := history
	if c.Transcript != nil || c.Project != nil {
		// Host projections can filter in place, including nested message parts.
		// Keep both the foreground history and any suffix outside their reach.
		raw, err := json.Marshal(history)
		if err != nil {
			return "", nil, err
		}
		transcript = nil
		if err := json.Unmarshal(raw, &transcript); err != nil {
			return "", nil, err
		}
	}
	if c.Transcript != nil {
		transcript, err = c.Transcript(transcript)
		if err != nil {
			return "", nil, err
		}
	}
	transcript = c.summaryMessages(core.HandoffMessages(transcript))
	projected, err := fingerprint(transcript)
	if err != nil {
		return "", nil, err
	}
	identity := projectionDigest([]any{c.Scope, c.policy(), m.Provider(), m.Model(), system, c.Instructions, prefix, projected})
	if identity == "" {
		return "", nil, errors.New("invalid background summary identity")
	}
	return identity, transcript, nil
}

// StartSummary snapshots an already completed prefix outside the session lock.
// Pending messages and input snapshots stay with the foreground host.
func (c Compactor) StartSummary(ctx context.Context, m model.LanguageModel, system string, history []model.Message) (*SummaryCandidate, error) {
	return c.startSummary(ctx, m, c.summarySystem(system), history, nil)
}

func (c Compactor) startSummary(ctx context.Context, m model.LanguageModel, system string, history []model.Message, owner *BackgroundSummary) (*SummaryCandidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.Model != nil {
		m = c.Model
	}
	end, err := c.completedPrefix(history)
	if err != nil {
		return nil, err
	}
	identity, transcript, err := c.summarySnapshot(m, system, history[:end])
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(transcript)
	if err != nil {
		return nil, err
	}
	var snapshot []model.Message
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return nil, err
	}
	work, cancel := context.WithCancel(ctx)
	p := &SummaryCandidate{end: end, scope: c.Scope, policy: c.policy(), identity: identity, ready: make(chan struct{}), finished: make(chan struct{}), cancel: cancel, canceled: work.Done()}
	if owner != nil && !owner.current.CompareAndSwap(nil, p) {
		cancel()
		return nil, nil
	}
	if owner != nil && owner.closed.Load() {
		owner.discard()
		close(p.ready)
		close(p.finished)
		return nil, context.Canceled
	}
	// Avoid invoking host callbacks or retrying with a shortened prefix.
	worker := Compactor{Instructions: c.Instructions, exactSummary: true}
	if c.MaxRetries != nil {
		worker.MaxRetries = new(*c.MaxRetries)
	}
	split := splitTurn(history, end)
	go func() {
		defer close(p.finished)
		p.summary, p.err = worker.summarizePrefix(work, summaryUsageModel{m, p}, system, snapshot, split)
		close(p.ready)
		if owner != nil && owner.save != nil && work.Err() == nil && p.outcome.Load() == summaryPending {
			// A missed checkpoint remains eligible in memory and will be
			// offered again at the next foreground boundary.
			_ = owner.save(work, p.update)
		}
	}()
	return p, nil
}

func (c Compactor) trySummary(m model.LanguageModel, system string, completed []model.Message) *SummaryCandidate {
	p := c.Candidate
	if p == nil || !p.consumed.CompareAndSwap(false, true) {
		return nil
	}
	select {
	case <-p.ready:
		if p.err != nil || p.end > len(completed) {
			p.Cancel()
			return nil
		}
	default:
		p.Cancel()
		return nil
	}
	identity, _, err := c.summarySnapshot(m, system, completed[:p.end])
	if err != nil || identity != p.identity {
		p.Cancel()
		return nil
	}
	select {
	case <-p.canceled:
		return nil
	default:
		return p
	}
}
