package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"clara/internal/session"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func (c *Conversation) Search(ctx context.Context, query appwire.SearchQuery) (appwire.SearchPage, error) {
	return session.Search(ctx, c.Host.Config.Home, c.Workspace.Root, c.Store.Meta().ID, query)
}

func (c *Conversation) messageSearch() tool.Tool {
	return tool.Func(tool.Definition{
		Name: "message_search", Description: "Search saved conversation text. Use project scope to search other conversations in this project.",
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, query appwire.SearchQuery) (tool.Result, error) {
		page, err := c.Search(ctx, query)
		if err != nil {
			return tool.ErrorResult(c.Host.Config.Redact(err.Error())), nil
		}
		return tool.TextResult(jsonText(page)), nil
	})
}

func (c *Conversation) Fold(ctx context.Context) error {
	c.sessionMu.RLock()
	defer c.sessionMu.RUnlock()
	return c.Session.RewriteHistory(ctx, func(history []model.Message) ([]model.Message, error) {
		return prompt.FoldHistory(history, "Earlier exchanges were folded. Use message_search to retrieve their text when needed.")
	})
}

func (c *Conversation) InspectContext(ctx context.Context, mode prompt.Mode, review bool) (appwire.ContextSnapshot, error) {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	role := ""
	if review {
		mode, role = prompt.Plan, "reviewer"
	}
	c.sessionMu.RLock()
	history, window := c.Session.PromptSnapshot()
	c.sessionMu.RUnlock()
	prepare := c.prepare(mode, role, c.model, c.items, c.plan, true, preparation{inspect: true})
	_, prepared, err := prepare(ctx, core.PrepareStepFunctionOptions{Messages: history, ContextState: window})
	if err != nil {
		return appwire.ContextSnapshot{}, err
	}
	definitions := toolDefinitions(prepared.Tools)
	tokens, err := prompt.MeasureBreakdown(prepared.Messages, definitions)
	if err != nil {
		return appwire.ContextSnapshot{}, err
	}
	budget := c.compactor(profileOf(c.model))
	snapshot := appwire.ContextSnapshot{
		Model: c.model.Model(), Mode: string(mode), ContextWindow: budget.BudgetTokens,
		CompactionThreshold: budget.TriggerTokens, Tokens: appwire.ContextTokens(tokens),
		Prompt: []appwire.ContextMessage{}, History: []appwire.ContextMessage{}, Tools: []appwire.ContextTool{},
	}
	for _, message := range prepared.Messages {
		entry := contextMessage(message, c.Host.Config.Redact)
		if entry.Kind == "context" {
			snapshot.Prompt = append(snapshot.Prompt, entry)
		} else {
			snapshot.History = append(snapshot.History, entry)
		}
	}
	const historyLimit = 20
	snapshot.HistoryTotal = len(snapshot.History)
	snapshot.History = snapshot.History[max(0, len(snapshot.History)-historyLimit):]
	for _, definition := range definitions {
		schema := definition.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": definition.Parameters, "required": definition.Required}
		}
		body, err := json.Marshal(schema)
		if err != nil {
			return appwire.ContextSnapshot{}, err
		}
		snapshot.Tools = append(snapshot.Tools, appwire.ContextTool{
			Name: definition.Name, Description: c.Host.Config.Redact(definition.Description), InputSchema: body,
		})
	}
	return snapshot, nil
}

func contextMessage(message model.Message, redact func(string) string) appwire.ContextMessage {
	entry := appwire.ContextMessage{Role: string(message.Role)}
	if message.Metadata != nil {
		entry.Kind = message.Metadata.Kind
	}
	text := session.Text(message)
	if text == "" {
		for _, part := range message.Content {
			switch value := part.(type) {
			case model.ToolCallPart:
				text += fmt.Sprintf("[Tool call: %s] ", value.ToolName)
			case model.ToolResultPart:
				text += "[Tool result] "
			case model.FilePart:
				text += fmt.Sprintf("[Attachment: %s] ", value.Filename)
			}
		}
	}
	entry.Text = redact(text)
	const limit = 2048
	if entry.Kind != "context" && utf8.RuneCountInString(entry.Text) > limit {
		entry.Text = string([]rune(entry.Text)[:limit]) + "…"
	}
	return entry
}
