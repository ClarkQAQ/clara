package context

import (
	"context"
	"errors"
	"slices"
	"sync"

	"clara/internal/selected/chat/cloud/checkpoint"
	runevents "clara/internal/selected/chat/cloud/events"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/models/cloud"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/contextops"
)

type Editor struct {
	Persist     func(*checkpoint.Rewrite) error
	Compress    func(context.Context, *checkpoint.Rewrite, []model.Message) ([]model.Message, error)
	Start       func(context.Context, string) (string, error)
	Fail        func(string) error
	mu          sync.Mutex
	observed    []model.Message
	Replacement []model.Message
	Prefix      int
}

func (e *Editor) Prepare(history []model.Message) ([]model.Message, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	changed := e.Replacement != nil
	if changed {
		history = append(slices.Clone(e.Replacement), history[min(e.Prefix, len(history)):]...)
		e.Replacement = nil
	}
	e.observed = slices.Clone(history)
	return history, changed
}

func (e *Editor) Tools(language model.LanguageModel) []tool.Tool {
	return contextops.RewriteTools(func(ctx context.Context, action string) (result tool.Result, err error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.Replacement != nil {
			return tool.ErrorResult("Context rewrite is queued. Continue in the next step."), nil
		}
		rewrite := checkpoint.Rewrite{Prefix: len(e.observed)}
		if e.Start != nil {
			rewrite.Operation, err = e.Start(ctx, action)
			if err != nil {
				return tool.Result{}, err
			}
		}
		scheduled := false
		defer func() {
			if !scheduled && rewrite.Operation != "" {
				err = errors.Join(err, e.Fail(rewrite.Operation))
			}
		}()
		if action == "fold" {
			rewrite.History, err = runevents.FoldedHistory(e.observed)
			if err == nil {
				rewrite.Anchors = prompt.FoldedAnchors(e.observed)
			}
		} else if e.Compress != nil {
			rewrite.History, err = e.Compress(ctx, &rewrite, e.observed)
		} else {
			compact := prompting.ModelCompactor(language, nil)
			compact.Force = true
			rewrite.History, err = compact.Fit(relay.WithModelCall(ctx), language, prompting.AgentBase(language, ""), e.observed, nil)
		}
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		if rewrite.History == nil {
			return tool.ErrorResult("There is no history to compact"), nil
		}
		if e.Persist != nil {
			if err := e.Persist(&rewrite); err != nil {
				return tool.Result{}, err
			}
		}
		e.Replacement = rewrite.History
		e.Prefix = rewrite.Prefix
		scheduled = true
		return tool.TextResult("The context will update on the next step. Use clara__context__list to look up the original messages."), nil
	})
}

func (e *Editor) Observe(history []model.Message) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.observed = slices.Clone(history)
}
