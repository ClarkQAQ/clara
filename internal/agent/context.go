package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"

	"clara-cloud/ent"
	"clara-cloud/ent/agentcontext"
	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/apperror"
	"clara-code/pkg/core/prompt"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
)

var foldNotice = prompts.MustRender("context-folded", nil)

func foldedHistory(history []model.Message) ([]model.Message, error) {
	cut := prompt.ActiveTurn(history)
	if cut <= 0 {
		return nil, apperror.Wrap(ErrInvalid, "context_fold_empty", "There is no complete exchange to fold", nil)
	}
	pending := map[string]bool{}
	for _, message := range history[:cut] {
		for _, part := range message.Content {
			if call, ok := model.AsMessagePart[model.ToolCallPart](part); ok && !call.ProviderExecuted {
				pending[call.ToolCallID] = true
			}
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
				delete(pending, result.ToolCallID)
			}
		}
	}
	if len(pending) > 0 {
		return nil, apperror.Wrap(ErrInvalid, "context_fold_pending_tools", "Unfinished tool calls prevent folding the context", nil)
	}
	// Keep the complete active turn, including every pending tool call.
	notice := model.NewUserMessage(foldNotice)
	notice.Metadata = &model.MessageMetadata{Kind: "handoff"}
	return append([]model.Message{notice}, history[cut:]...), nil
}

func replaceAgentHistory(ctx context.Context, tx *ent.Tx, owner string, version int64, history []model.Message) error {
	raw, err := json.Marshal(history)
	if err != nil {
		return err
	}
	count, err := tx.AgentContext.Update().Where(agentcontext.ConversationIDEQ(owner), agentcontext.VersionEQ(version)).
		SetHistory(raw).ClearPromptWindow().AddVersion(1).Save(ctx)
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrBusy
	}
	return nil
}

// A tool schedules replacement of the observed prefix; the next step retains
// new tool results and steering appended after that prefix.
type contextRewrite struct {
	History   []model.Message
	Prefix    int
	Operation string `json:",omitempty"`
}

type contextEditor struct {
	persist     func(*contextRewrite) error
	compress    func(context.Context, []model.Message) ([]model.Message, error)
	start       func(context.Context, string) (string, error)
	fail        func(string) error
	mu          sync.Mutex
	observed    []model.Message
	replacement []model.Message
	prefix      int
}

func (e *contextEditor) prepare(history []model.Message) ([]model.Message, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	changed := e.replacement != nil
	if changed {
		history = append(slices.Clone(e.replacement), history[min(e.prefix, len(history)):]...)
		e.replacement = nil
	}
	e.observed = slices.Clone(history)
	return history, changed
}

var contextRewriteDescription = prompts.MustRender("tool-context_rewrite", nil)

func (e *contextEditor) tools(language model.LanguageModel) []tool.Tool {
	var tools []tool.Tool
	for _, action := range []string{"compress", "fold"} {
		tools = append(tools, tool.Func(tool.Definition{Name: action + "_context", Description: contextRewriteDescription, Effects: []tool.Effect{tool.EffectInteraction}}, func(ctx context.Context, _ struct{}) (result tool.Result, err error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.replacement != nil {
				return tool.ErrorResult("Context rewrite is queued. Continue in the next step."), nil
			}
			rewrite := contextRewrite{Prefix: len(e.observed)}
			if e.start != nil {
				rewrite.Operation, err = e.start(ctx, action)
				if err != nil {
					return tool.Result{}, err
				}
			}
			scheduled := false
			defer func() {
				if !scheduled && rewrite.Operation != "" {
					err = errors.Join(err, e.fail(rewrite.Operation))
				}
			}()
			if action == "fold" {
				rewrite.History, err = foldedHistory(e.observed)
			} else if e.compress != nil {
				rewrite.History, err = e.compress(ctx, e.observed)
			} else {
				compact := modelCompactor(language)
				compact.Force = true
				rewrite.History, err = compact.Fit(ctx, language, "", e.observed, nil)
			}
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			if rewrite.History == nil {
				return tool.ErrorResult("There is no history to compact"), nil
			}
			if e.persist != nil {
				if err := e.persist(&rewrite); err != nil {
					return tool.Result{}, err
				}
			}
			e.replacement = rewrite.History
			e.prefix = rewrite.Prefix
			scheduled = true
			return tool.TextResult("The context will update on the next step. Use message_search to look up the original messages."), nil
		}))
	}
	return tools
}

func (e *contextEditor) observe(history []model.Message) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.observed = slices.Clone(history)
}
