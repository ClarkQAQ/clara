package terminal

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"clara/pkg/appwire"
)

type searchState struct {
	query string
	next  *appwire.SearchCursor
}

func (a *app) searchConversations(text string) {
	query := appwire.SearchQuery{Query: text, Scope: "project"}
	if text == "" {
		if a.historySearch.next == nil {
			a.notice(errors.New("usage: /search TEXT"))
			return
		}
		query.Query, query.Cursor = a.historySearch.query, a.historySearch.next
	}
	a.operation("Searching conversations", func(ctx context.Context) operationResult {
		page, err := a.conv.Search(ctx, query)
		if err != nil {
			return operationResult{err: err}
		}
		state := &searchState{query: query.Query, next: page.Next}
		if len(page.Matches) == 0 {
			return operationResult{label: "No matching messages", search: state}
		}
		var rows []string
		for _, match := range page.Matches {
			rows = append(rows, fmt.Sprintf("%s · %s · %s\n%s", match.SessionID, match.TurnID, match.Role, match.Snippet))
		}
		if page.Next != nil {
			rows = append(rows, "/search for the next page")
		}
		return operationResult{label: strings.Join(rows, "\n\n"), search: state}
	})
}

func (a *app) inspectContext() {
	mode := a.mode
	a.operation("Inspecting model context", func(ctx context.Context) operationResult {
		snapshot, err := a.conv.InspectContext(ctx, mode, false)
		if err != nil {
			return operationResult{err: err}
		}
		return operationResult{label: renderContext(snapshot)}
	})
}

func renderContext(snapshot appwire.ContextSnapshot) string {
	var out strings.Builder
	fmt.Fprintf(&out, "%s · %s\nEstimated input %s / %s tokens · Prompt %s · History %s · Tools %s\n",
		snapshot.Model, snapshot.Mode, tokenCount(snapshot.Tokens.InputTokens), tokenCount(snapshot.ContextWindow),
		tokenCount(snapshot.Tokens.PromptTokens), tokenCount(snapshot.Tokens.HistoryTokens), tokenCount(snapshot.Tokens.ToolTokens))
	out.WriteString("\nPrompt\n")
	for _, message := range snapshot.Prompt {
		fmt.Fprintf(&out, "%s\n%s\n\n", message.Role, message.Text)
	}
	fmt.Fprintf(&out, "History (%d of %d messages)\n", len(snapshot.History), snapshot.HistoryTotal)
	for _, message := range snapshot.History {
		fmt.Fprintf(&out, "%s\n%s\n\n", message.Role, message.Text)
	}
	fmt.Fprintf(&out, "Tools (%d)\n", len(snapshot.Tools))
	for _, tool := range snapshot.Tools {
		fmt.Fprintf(&out, "%s\n%s\n%s\n\n", tool.Name, tool.Description, tool.InputSchema)
	}
	return strings.TrimSpace(out.String())
}
