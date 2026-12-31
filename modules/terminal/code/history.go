package terminal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"clara/pkg/appwire"
)

type searchState struct {
	query string
	next  *appwire.MessagePosition
}

func (a *app) searchConversations(text string) {
	query := appwire.SearchQuery{Query: text, Scope: "project", Occurrences: true}
	if text == "" {
		if a.historySearch.next == nil {
			a.notice(errors.New("usage: /search TEXT"))
			return
		}
		query.Query, query.After = a.historySearch.query, a.historySearch.next
	}
	a.operation("Searching conversations", func(ctx context.Context) operationResult {
		page, err := a.conv.Store.Search(ctx, query)
		if err != nil {
			return operationResult{err: err}
		}
		state := &searchState{query: query.Query, next: page.NextOccurrence}
		title := "Search"
		if page.IncompleteHistory {
			title += " · Incomplete history"
		}
		if len(page.Matches) == 0 {
			return operationResult{label: title + " · No matching messages", search: state}
		}
		p := &picker{kind: "search", title: title + " · " + query.Query, matches: page.Matches}
		for _, hit := range page.Matches {
			p.items = append(p.items, choice{label: fmt.Sprintf("%s · %d · %s · %s", hit.Role, hit.Offset, hit.Snippet, hit.SessionID)})
		}
		if page.NextOccurrence != nil {
			p.items = append(p.items, choice{label: "Next page"})
		}
		return operationResult{picker: p, search: state}
	})
}

func (a *app) readMessage(results *picker, anchor *appwire.MessagePosition) {
	if anchor == nil {
		return
	}
	a.operation("Reading message", func(ctx context.Context) operationResult {
		page, err := a.conv.Store.ReadMessages(ctx, appwire.MessageQuery{Anchor: *anchor})
		if err != nil {
			return operationResult{err: err}
		}
		m := page.Message
		title := fmt.Sprintf("%s · %s · %d–%d/%d · %s · %s", m.Role, m.Coverage, anchor.Offset, anchor.Offset+utf8.RuneCountInString(m.Text), m.TotalChars, anchor.SessionID, anchor.TurnID)
		text := m.Text
		for _, file := range m.Attachments {
			text += "\n" + file.Filename + " · " + file.Hash
			if file.Unavailable {
				text += " · Unavailable"
			}
		}
		return operationResult{picker: &picker{kind: "message", title: title, message: &page, previous: results, preview: text}}
	})
}

func (a *app) inspectContext() {
	mode := a.mode
	a.operation("Inspecting model context", func(ctx context.Context) operationResult {
		snapshot, err := a.conv.InspectContext(ctx, mode)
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
	if snapshot.ContextWindow > 0 {
		fmt.Fprintln(&out, compactionThresholds(snapshot.CompactionThreshold, snapshot.BackgroundCompactionThreshold))
	}
	if prefix := snapshot.LastPrefix; prefix != nil {
		fmt.Fprintf(&out, "Last request prefix · %s · %d/%d messages · ~%d matching tokens · ~%d additional · %d changes (~%d tokens)\n",
			prefix.Reason, prefix.MatchingMessages, prefix.PreviousMessages, prefix.MatchingTokens, prefix.AdditionalTokens,
			prefix.ChangedFragments, prefix.ChangedTokens)
	}
	out.WriteString("\nActive prompt\n")
	group := ""
	for _, section := range snapshot.PromptSections {
		if group != section.Group {
			group = section.Group
			fmt.Fprintf(&out, "\n%s\n", promptGroup(group))
		}
		fmt.Fprintf(&out, "%s\n%s\n\n", promptSource(section), section.Text)
	}
	if len(snapshot.PromptSections) == 0 {
		for _, message := range snapshot.Prompt {
			fmt.Fprintf(&out, "%s\n%s\n\n", message.Role, message.Text)
		}
	}
	fmt.Fprintf(&out, "History (%d of %d messages)\n", len(snapshot.History), snapshot.HistoryTotal)
	changes := make(map[int64][]appwire.ContextPrompt)
	for _, change := range snapshot.Injections {
		changes[change.Before] = append(changes[change.Before], change)
	}
	for i, message := range snapshot.History {
		index := int64(snapshot.HistoryTotal - len(snapshot.History) + i + 1)
		for _, change := range changes[index] {
			fmt.Fprintf(&out, "  %s · %s\n", change.Operation, promptSource(change))
		}
		fmt.Fprintf(&out, "#%d %s\n%s\n\n", index, message.Role, message.Text)
	}
	if tail := changes[int64(snapshot.HistoryTotal)+1]; len(tail) > 0 {
		out.WriteString("Next request\n")
		for _, change := range tail {
			fmt.Fprintf(&out, "  %s · %s\n", change.Operation, promptSource(change))
		}
	}
	fmt.Fprintf(&out, "Tools (%d)\n", len(snapshot.Tools))
	for _, tool := range snapshot.Tools {
		fmt.Fprintf(&out, "%s\n%s\n%s\n\n", tool.Name, tool.Description, tool.InputSchema)
	}
	return strings.TrimSpace(out.String())
}

func promptSource(section appwire.ContextPrompt) string {
	label := section.Kind + " · " + section.Role + " · " + section.Source
	if section.Scope != "" {
		label += " · " + section.Scope
	}
	return label
}

func promptGroup(group string) string {
	switch group {
	case "core":
		return "Core instructions"
	case "capabilities":
		return "Capabilities and permissions"
	case "mode":
		return "Collaboration mode"
	case "workspace":
		return "Workspace instructions"
	case "resources":
		return "Skills and knowledge"
	case "environment":
		return "Environment"
	case "task":
		return "Task and memory"
	default:
		return group
	}
}
