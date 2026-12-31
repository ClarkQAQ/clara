package coding

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/models"
	"clara/pkg/util/errs"
)

func (c *Conversation) modelList() tool.Tool {
	return models.List(func(ctx context.Context) ([]models.Option, string, error) {
		config := c.CurrentConfig()
		current := c.Store.Meta().Model
		options := make([]models.Option, 0, len(config.Models))
		fallback := config.DefaultModel
		for alias, profile := range config.Models {
			if profile.Visibility == "hidden" && alias != current {
				continue
			}
			option := models.Option{Alias: alias, DisplayName: cmp.Or(profile.DisplayName, alias), ReasoningLevels: []models.Level{}}
			for _, level := range profile.Levels() {
				if level == "" {
					continue
				}
				option.ReasoningLevels = append(option.ReasoningLevels, models.Level{Level: string(level), DisplayName: profile.ReasoningLabels[string(level)]})
			}
			options = append(options, option)
		}
		if p, ok := config.Models[fallback]; !ok || p.Visibility == "hidden" {
			fallback = current
		}
		return options, fallback, ctx.Err()
	}, errs.New(errs.CodeInvalidArgument, "invalid request"))
}

const foldNotice = "Earlier exchanges were folded. Use clara__context__list to retrieve their text when needed."

type contextEditKey struct{}
type contextEdit func(context.Context, string) (tool.Result, error)

func rewriteWorkingContext(ctx context.Context, action string) (tool.Result, error) {
	edit, ok := ctx.Value(contextEditKey{}).(contextEdit)
	if !ok {
		return tool.ErrorResult("Context editing requires an active model step."), nil
	}
	return edit(ctx, action)
}

// Each active run owns one queue. Replacing the observed prefix at the next
// prepare boundary keeps the tool result, steering and pinned inputs intact.
type contextEdits struct {
	mu   sync.Mutex
	next *contextReplacement
}

type contextReplacement struct {
	prefix   int
	history  []model.Message
	window   prompt.Window
	duration time.Duration
}

func (e *contextEdits) take() *contextReplacement {
	e.mu.Lock()
	defer e.mu.Unlock()
	next := e.next
	e.next = nil
	return next
}

func (e *contextEdits) bind(ctx context.Context, history []model.Message, window prompt.Window, base string, language model.LanguageModel, budget prompt.Compactor) context.Context {
	observed := slices.Clone(history)
	edit := func(ctx context.Context, action string) (tool.Result, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return tool.Result{}, err
		}
		if e.next != nil {
			return tool.ErrorResult("A context change is already queued for the next step."), nil
		}
		active := prompt.ActiveTurn(observed)
		if active == 0 {
			return tool.ErrorResult("There is no earlier exchange to " + action + "."), nil
		}
		var err error
		next := contextReplacement{prefix: len(observed)}
		start := time.Now()
		if action == "fold" {
			next.history, err = prompt.FoldHistory(observed, foldNotice)
			if err == nil {
				next.window, err = window.Remap(next.history, prompt.FoldedAnchors(observed))
			}
		} else {
			budget.Force = true
			budget.PendingFrom = &active
			budget.Transcript = window.Prefix
			budget.AssembleCompacted = func(messages []model.Message, anchors []int) ([]model.Message, error) {
				remapped, err := window.Remap(messages, anchors)
				if err != nil {
					return nil, err
				}
				next.window = remapped
				return remapped.Prefix(messages)
			}
			next.history, err = budget.Fit(ctx, language, base, observed, nil)
		}
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		if len(next.history) == 0 {
			return tool.ErrorResult("There is no completed history to " + action + "."), nil
		}
		if err := ctx.Err(); err != nil {
			return tool.Result{}, err
		}
		next.duration = time.Since(start)
		e.next = &next
		return tool.TextResult("The context will update on the next step. Use clara__context__list to look up the original messages."), nil
	}
	return context.WithValue(ctx, contextEditKey{}, contextEdit(edit))
}

func (r *contextReplacement) apply(history []model.Message, inputs []prompt.InputSnapshot) ([]model.Message, error) {
	if len(history) < r.prefix {
		return nil, errors.New("working history changed before context rewrite")
	}
	for i := range inputs {
		if inputs[i].At < r.prefix {
			return nil, errors.New("a pending input overlaps the context rewrite")
		}
		inputs[i].At += len(r.history) - r.prefix
	}
	return append(r.history, history[r.prefix:]...), nil
}
