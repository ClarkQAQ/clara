package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	session "clara/internal/store/code"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func (c *Conversation) Search(ctx context.Context, query appwire.SearchQuery) (appwire.SearchPage, error) {
	return c.Store.Search(ctx, query)
}

func (c *Conversation) ReadMessages(ctx context.Context, query appwire.MessageQuery) (appwire.MessagePage, error) {
	return c.Store.ReadMessages(ctx, query)
}

func (c *Conversation) LatestUserMessage(ctx context.Context) (appwire.MessagePosition, error) {
	return c.Store.LatestUserMessage(ctx)
}

func (c *Conversation) messageRead() tool.Tool {
	return tool.Func(tool.Definition{
		Name: "message_read", OutputSchema: tool.ResultSchema[appwire.MessagePage](), Description: "Read a saved visible message. Copy sessionId, turnId, sequence and Unicode offset from a message_search hit into anchor. Use offset 0 for the start. Follow continue or earlier for more text, previous or next for adjacent messages in the same branch. Check coverage and unavailable attachments before quoting.",
		Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, query appwire.MessageQuery) (tool.Result, error) {
		page, err := c.ReadMessages(ctx, query)
		if err != nil {
			return tool.ErrorResult(c.Host.Config.Redact(err.Error())), nil
		}
		return tool.TextResult(jsonText(page)), nil
	})
}

func (c *Conversation) messageSearch() tool.Tool {
	return tool.Func(tool.Definition{
		Name: "message_search", OutputSchema: tool.ResultSchema[appwire.SearchPage](), Description: "Search visible conversation text literally, case sensitive. Page by turn with cursor or by occurrence with after. Use message_read to check originals and subsequent corrections. incompleteHistory means older text may be missing.",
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
	return c.fold(ctx)
}

func (c *Conversation) InspectContext(ctx context.Context, mode prompt.Mode, review bool) (appwire.ContextSnapshot, error) {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	role := ""
	var preview prompt.Window
	options := preparation{inspect: true, preview: &preview}
	if turn := c.Store.ActiveTurn(); turn != nil && turn.PlanID != "" {
		plan, document, err := c.Store.PlanDocument(ctx, turn.PlanID, false)
		if err != nil {
			return appwire.ContextSnapshot{}, err
		}
		options.tracked = &planRun{PlanExecution: session.PlanExecution{Plan: plan}, document: document}
		mode = prompt.Execute
	} else if review {
		mode, role = prompt.Plan, "reviewer"
	}
	c.sessionMu.RLock()
	history, window, inputs := c.Session.PromptSnapshotWithInputs()
	c.sessionMu.RUnlock()
	options.runtime = c.turnRuntime(mode, review, options.tracked)
	items, checklist := c.turnTools(options.tracked, options.runtime)
	prepare := c.prepare(mode, role, c.model, items, checklist, true, options)
	_, prepared, err := prepare(ctx, core.PrepareStepFunctionOptions{Messages: history, ContextState: window, Inputs: inputs})
	if err != nil {
		return appwire.ContextSnapshot{}, err
	}
	definitions := core.CodeModeDefinitions(prepared.Tools)
	tokens, err := prompt.MeasureBreakdown(prepared.Messages, definitions)
	if err != nil {
		return appwire.ContextSnapshot{}, err
	}
	budget := c.compactor(profileOf(c.model))
	active, injections := preview.Inspect(prompt.Base(prompt.Config{Role: role}))
	snapshot := appwire.ContextSnapshot{
		Model: c.model.Model(), Mode: string(mode), RuntimeMode: options.runtime.Mode, ContextWindow: budget.BudgetTokens,
		CompactionThreshold: budget.BlockingThreshold(), Tokens: appwire.ContextTokens(tokens),
		Prompt: []appwire.ContextMessage{}, History: []appwire.ContextMessage{}, Tools: []appwire.ContextTool{},
		PromptSections: contextPrompts(active, c.Host.Config.Redact), Injections: contextPrompts(injections, c.Host.Config.Redact),
	}
	if budget.Policy.BackgroundTokens > 0 {
		snapshot.BackgroundCompactionThreshold = new(budget.BackgroundThreshold())
	}
	snapshot.LastPrefix = (*appwire.ContextPrefix)(preview.LastPrefix())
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
		body, err := json.Marshal(definition.InputSchema)
		if err != nil {
			return appwire.ContextSnapshot{}, err
		}
		snapshot.Tools = append(snapshot.Tools, appwire.ContextTool{
			Name: definition.Name, Description: c.Host.Config.Redact(definition.Description), InputSchema: body,
		})
	}
	return snapshot, nil
}

func contextPrompts(previews []prompt.Preview, redact func(string) string) []appwire.ContextPrompt {
	sections := make([]appwire.ContextPrompt, len(previews))
	for i, p := range previews {
		p.Text, p.Source, p.Scope = redact(p.Text), redact(p.Source), redact(p.Scope)
		sections[i] = appwire.ContextPrompt(p)
	}
	return sections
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
