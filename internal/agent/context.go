package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"sync"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/core/prompt"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
)

var foldNotice = prompts.MustRender("context-folded", nil)

func foldedHistory(history []model.Message) ([]model.Message, error) {
	cut := prompt.ActiveTurn(history)
	if cut <= 0 {
		return nil, fmt.Errorf("%w: 没有可折叠的完整历史交流", ErrInvalid)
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
		return nil, fmt.Errorf("%w: 旧上下文包含未完成的工具调用，不能折叠", ErrInvalid)
	}
	// Keep the complete active turn, including every pending tool call.
	notice := model.NewUserMessage(foldNotice)
	notice.Metadata = &model.MessageMetadata{Kind: "handoff"}
	return append([]model.Message{notice}, history[cut:]...), nil
}

func (s *Service) Fold(ctx context.Context, account, owner string) error {
	return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		if _, err := mutableConversation(ctx, query.New(tx), account, owner); err != nil {
			return err
		}
		if err := ensureIdle(ctx, tx, owner); err != nil {
			return err
		}
		source, err := readHistory(ctx, tx, owner)
		if err != nil {
			return err
		}
		history, err := foldedHistory(source.history)
		if err != nil {
			return err
		}
		return replaceAgentHistory(ctx, tx, owner, source.version, history)
	})
}

func replaceAgentHistory(ctx context.Context, tx *sql.Tx, owner string, version int64, history []model.Message) error {
	raw, err := json.Marshal(history)
	if err != nil {
		return err
	}
	count, err := query.New(tx).ReplaceAgentHistory(ctx, query.ReplaceAgentHistoryParams{
		OwnerID: owner, History: raw, ExpectedVersion: version,
	})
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
	History []model.Message
	Prefix  int
}

type contextEditor struct {
	persist     func(*contextRewrite) error
	compress    func(context.Context, []model.Message) ([]model.Message, error)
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
	for _, action := range []string{"compress_context", "fold_context"} {
		tools = append(tools, tool.Func(tool.Definition{Name: action, Description: contextRewriteDescription, Effects: []tool.Effect{tool.EffectInteraction}}, func(ctx context.Context, _ struct{}) (tool.Result, error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.replacement != nil {
				return tool.ErrorResult("上下文已等待重写，请在下一步骤继续"), nil
			}
			var replacement []model.Message
			var err error
			if action == "fold_context" {
				replacement, err = foldedHistory(e.observed)
			} else if e.compress != nil {
				replacement, err = e.compress(ctx, e.observed)
			} else {
				compact := modelCompactor(language)
				compact.Force = true
				replacement, err = compact.Fit(ctx, language, "", e.observed, nil)
			}
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			if replacement == nil {
				return tool.ErrorResult("没有可压缩的历史"), nil
			}
			if e.persist != nil {
				if err := e.persist(&contextRewrite{History: replacement, Prefix: len(e.observed)}); err != nil {
					return tool.Result{}, err
				}
			}
			e.replacement = replacement
			e.prefix = len(e.observed)
			return tool.TextResult("上下文将在下一步骤更新；原始消息保留，可使用 message_search 查询。"), nil
		}))
	}
	return tools
}

func (e *contextEditor) observe(history []model.Message) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.observed = slices.Clone(history)
}
