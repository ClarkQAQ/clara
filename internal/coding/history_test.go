package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	session "clara/internal/store/code"
	"clara/pkg/appwire"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestContextInspectionKeepsRunningInputRules(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	started, finish := make(chan struct{}), make(chan struct{})
	c, _ := testHost(t, t.TempDir(), fixtureModel{reply: func(model.Call) (*model.Response, error) {
		close(started)
		select {
		case <-finish:
			return demoText("Done."), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}})
	writeTestFile(t, c.Workspace.Cwd, "AGENTS.md", "initial-rule")
	run, err := c.Start(ctx, prompt.Plan, "Inspect the project", false)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	writeTestFile(t, c.Workspace.Cwd, "AGENTS.md", "next-rule")
	check := func(rule string) {
		t.Helper()
		preview, err := c.InspectContext(ctx, prompt.Plan, false)
		if err != nil || !slices.ContainsFunc(preview.PromptSections, func(section appwire.ContextPrompt) bool {
			return section.Group == "workspace" && strings.Contains(section.Text, rule)
		}) {
			t.Fatalf("inspection missing %q: %v", rule, err)
		}
	}
	check("initial-rule")
	close(finish)
	if _, err := run.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	check("next-rule")
}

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
	if len(snapshot.PromptSections) == 0 || snapshot.PromptSections[0].Group != "core" ||
		len(snapshot.Injections) == 0 || snapshot.Injections[0].Before != 1 || snapshot.Injections[0].Operation != "add" ||
		snapshot.LastPrefix == nil || snapshot.LastPrefix.Reason != "append" || snapshot.LastPrefix.MatchingTokens == 0 {
		t.Fatal("missing active prompts or injection anchors")
	}
	next, err := c.InspectContext(t.Context(), prompt.Plan, false)
	if err != nil || next.LastPrefix == nil || *next.LastPrefix != *snapshot.LastPrefix || !slices.ContainsFunc(next.Injections, func(section appwire.ContextPrompt) bool {
		return section.Kind == "collaboration_mode" && section.Group == "mode" && section.Operation == "replace" &&
			section.Before == int64(len(before)+1) && strings.Contains(section.Text, "Current mode: plan")
	}) {
		t.Fatalf("pending mode change missing after message %d: %v", len(before), err)
	}
	inspected, err := c.Store.Load(t.Context(), c.Session.ID())
	if err != nil || inspected.Revision != state.Revision {
		t.Fatalf("inspection modified the checkpoint: revision %d, err %v", inspected.Revision, err)
	}
	if err := c.Fold(t.Context()); err != nil {
		t.Fatal(err)
	}
	history, window := c.Session.PromptSnapshot()
	restored, err := prompt.LoadWindow(window)
	if err != nil || !restored.Matches(history) {
		t.Fatalf("folded prompt window did not follow its transcript: %v", err)
	}
	if len(history) >= len(before) ||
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
	input := jsonText(appwire.MessageQuery{Anchor: toolPage.Matches[0].Position()})
	response, err = c.messageRead().Run(t.Context(), model.ToolCall{Input: input})
	var read appwire.MessagePage
	if err != nil || json.Unmarshal([]byte(response.Content), &read) != nil || read.Message.Text != "Demo response: 旧线索 before folding" || read.Next == nil {
		t.Fatalf("read original after folding: %+v, %v", read, err)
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
		conv, err := host.Open(t.Context(), workspace, store, nil)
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

func TestBranchCorrectionsAfterFoldCompactAndRestart(t *testing.T) {
	ctx := t.Context()
	original, host := testHost(t, t.TempDir(), DemoModel{})
	finish(t, original, prompt.Execute, "Proposal 绘图 use dark blue")
	child, err := original.Store.Fork(ctx, -1)
	if err != nil {
		t.Fatal(err)
	}
	branch, err := host.Open(ctx, original.Workspace, child, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer branch.Close()
	for _, tc := range []struct {
		chat     *Conversation
		decision string
	}{{original, "Yes, keep it."}, {branch, "No, switch to green."}} {
		finish(t, tc.chat, prompt.Execute, tc.decision)
		finish(t, tc.chat, prompt.Execute, "Next topic.")
		if err := tc.chat.Fold(ctx); err != nil {
			t.Fatal(err)
		}
		if err := tc.chat.Compact(ctx); err != nil {
			t.Fatal(err)
		}
		meta := tc.chat.Store.Meta()
		if err := tc.chat.Close(); err != nil {
			t.Fatal(err)
		}
		store, err := session.Open(host.Config.Home, meta.ID, meta.Project)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		page, err := store.Search(ctx, appwire.SearchQuery{Query: "绘图", Occurrences: true})
		if err != nil || len(page.Matches) != 2 || page.Matches[1].Role != "assistant" {
			t.Fatalf("original proposal: %+v, %v", page, err)
		}
		proposal, err := store.ReadMessages(ctx, appwire.MessageQuery{Anchor: page.Matches[1].Position()})
		if err != nil || proposal.Next == nil {
			t.Fatalf("next position: %+v, %v", proposal, err)
		}
		decision, err := store.ReadMessages(ctx, appwire.MessageQuery{Anchor: *proposal.Next})
		if err != nil || decision.Message.Text != tc.decision || decision.Message.Role != "user" {
			t.Fatalf("decision in %s: %+v, %v", meta.ID, decision, err)
		}
	}
}

func TestTruncatedReplyCoverage(t *testing.T) {
	c, _ := testHost(t, t.TempDir(), fixtureModel{reply: func(model.Call) (*model.Response, error) {
		response := demoText("partial output")
		response.FinishReason = model.FinishReasonLength
		return response, nil
	}})
	run, err := c.Start(t.Context(), prompt.Execute, "Long task", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(t.Context()); err == nil {
		t.Fatal("model truncation was treated as success")
	}
	page, err := c.Search(t.Context(), appwire.SearchQuery{Query: "partial output", Occurrences: true})
	if err != nil || len(page.Matches) != 1 || page.Matches[0].Coverage != "partial" {
		t.Fatalf("missing truncation marker: %+v, %v", page, err)
	}
	if _, err := c.DraftSkill(t.Context(), []string{run.ID}); err == nil {
		t.Fatal("incomplete turn was eligible for a skill")
	}
}

func TestArchiveExplicitPromptAndLegacyACPSearch(t *testing.T) {
	ctx := t.Context()
	c, _ := testHost(t, t.TempDir(), DemoModel{})
	call := c.Call(prompt.Execute, false)
	call.Messages = []model.Message{model.NewUserMessage("prefilled user context")}
	call.Prompt = "actual input actual input"
	run, err := c.Session.Start(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	latest, err := c.LatestUserMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	page, err := c.ReadMessages(ctx, appwire.MessageQuery{Anchor: latest})
	if err != nil || page.Previous != nil || page.Message.Text != call.Prompt {
		t.Fatalf("supplied history attributed to user: %+v, %v", page, err)
	}
	query := appwire.SearchQuery{Query: "actual input", Occurrences: true}
	legacy, err := c.acpSearch(ctx, query, false)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(legacy)
	var results struct {
		Matches []map[string]any `json:"matches"`
	}
	if err != nil || json.Unmarshal(body, &results) != nil || len(results.Matches) != 1 || len(results.Matches[0]) != 4 || results.Matches[0]["role"] != "user" {
		t.Fatalf("legacy ACP shape: %s, %v", body, err)
	}
	rich, err := c.acpSearch(ctx, query, true)
	if err != nil || len(rich.(appwire.SearchPage).Matches) < 2 {
		t.Fatalf("occurrence search: %+v, %v", rich, err)
	}
}
