package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"unicode/utf8"

	session "clara/internal/store/code"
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
	items := c.items
	if options.runtime.Mode == core.Persistent && !options.runtime.Planning {
		items = append(slices.Clone(items), options.runtime.Sleep())
	}
	prepare := c.prepare(mode, role, c.model, items, c.plan, true, options)
	_, prepared, err := prepare(ctx, core.PrepareStepFunctionOptions{Messages: history, ContextState: window, Inputs: inputs})
	if err != nil {
		return appwire.ContextSnapshot{}, err
	}
	definitions := core.ToolDefinitions(prepared.Tools)
	tokens, err := prompt.MeasureBreakdown(prepared.Messages, definitions)
	if err != nil {
		return appwire.ContextSnapshot{}, err
	}
	budget := c.compactor(profileOf(c.model))
	active, injections := preview.Inspect(prompt.Default("base"))
	snapshot := appwire.ContextSnapshot{
		Model: c.model.Model(), Mode: string(mode), RuntimeMode: options.runtime.Mode, ContextWindow: budget.BudgetTokens,
		CompactionThreshold: budget.TriggerTokens, Tokens: appwire.ContextTokens(tokens),
		Prompt: []appwire.ContextMessage{}, History: []appwire.ContextMessage{}, Tools: []appwire.ContextTool{},
		PromptSections: contextPrompts(active, c.Host.Config.Redact), Injections: contextPrompts(injections, c.Host.Config.Redact),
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
