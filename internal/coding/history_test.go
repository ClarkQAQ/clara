package coding

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"clara/internal/session"
	"clara/pkg/appwire"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestConversationContextAndSearchAfterFold(t *testing.T) {
	c, _ := testHost(t, t.TempDir(), DemoModel{})
	finish(t, c, prompt.Execute, "旧线索 before folding")
	finish(t, c, prompt.Execute, "Most recent question")
	before := c.Session.Messages()
	state, err := c.Store.Load(t.Context(), c.Session.ID())
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := c.InspectContext(t.Context(), prompt.Execute, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Prompt) == 0 || len(snapshot.History) < 4 ||
		!slices.ContainsFunc(snapshot.Tools, func(tool appwire.ContextTool) bool {
			return tool.Name == "message_search" && json.Valid(tool.InputSchema)
		}) {
		t.Fatalf("incomplete context: %d prompt sections, %d history messages, %d tools", len(snapshot.Prompt), len(snapshot.History), len(snapshot.Tools))
	}
	if snapshot.Tokens.InputTokens != snapshot.Tokens.PromptTokens+snapshot.Tokens.HistoryTokens+snapshot.Tokens.ToolTokens {
		t.Fatalf("inconsistent token estimates: %+v", snapshot.Tokens)
	}
	inspected, err := c.Store.Load(t.Context(), c.Session.ID())
	if err != nil || inspected.Revision != state.Revision {
		t.Fatalf("inspection modified the checkpoint: revision %d, err %v", inspected.Revision, err)
	}
	if err := c.Fold(t.Context()); err != nil {
		t.Fatal(err)
	}
	history, window := c.Session.PromptSnapshot()
	if len(history) >= len(before) || len(window) != 0 ||
		history[0].Metadata == nil || history[0].Metadata.Kind != "handoff" ||
		!strings.Contains(session.Text(history[1]), "Most recent question") {
		t.Fatalf("unexpected folded context: %+v", history)
	}
	page, err := c.Search(t.Context(), appwire.SearchQuery{Query: "旧线索"})
	if err != nil || len(page.Matches) != 1 || page.Matches[0].Role != "user" {
		t.Fatalf("folded message cannot be found: %+v, %v", page, err)
	}
	response, err := c.messageSearch().Run(t.Context(), model.ToolCall{Input: `{"query":"Demo response: 旧线索"}`})
	if err != nil {
		t.Fatal(err)
	}
	var toolPage appwire.SearchPage
	if err := json.Unmarshal([]byte(response.Content), &toolPage); err != nil ||
		len(toolPage.Matches) != 1 || toolPage.Matches[0].Role != "assistant" {
		t.Fatalf("matching assistant response: %+v, %v", toolPage, err)
	}
	finish(t, c, prompt.Execute, "Conversation still works")
}

func TestConversationSearchPagingAndProjectScope(t *testing.T) {
	c, host := testHost(t, t.TempDir(), DemoModel{})
	for i := range 21 {
		finish(t, c, prompt.Execute, fmt.Sprintf("shared search phrase %02d", i))
	}
	open := func(workspace Workspace) *Conversation {
		t.Helper()
		store := session.New(host.Config.Home, session.Meta{Project: workspace.Root, Cwd: workspace.Cwd, Model: "fixture"})
		conv, err := host.Open(t.Context(), workspace, store, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conv.Close() })
		return conv
	}
	project := open(c.Workspace)
	finish(t, project, prompt.Execute, "shared search phrase in another session")
	foreignWorkspace, err := ResolveWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	foreign := open(foreignWorkspace)
	finish(t, foreign, prompt.Execute, "shared search phrase in another project")

	query := appwire.SearchQuery{Query: "shared search phrase", Scope: "project"}
	first, err := c.Search(t.Context(), query)
	if err != nil || len(first.Matches) != 20 || first.Next == nil ||
		first.Matches[0].SessionID != project.Session.ID() {
		t.Fatalf("unexpected first page: %+v, %v", first, err)
	}
	query.Cursor = first.Next
	last, err := c.Search(t.Context(), query)
	if err != nil || len(last.Matches) != 2 || last.Next != nil ||
		!strings.HasSuffix(last.Matches[0].Snippet, "01") || !strings.HasSuffix(last.Matches[1].Snippet, "00") {
		t.Fatalf("unexpected last page: %+v, %v", last, err)
	}
}
