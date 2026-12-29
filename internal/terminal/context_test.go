package terminal

import (
	"strings"
	"testing"

	"clara/pkg/appwire"
)

func TestContextReportFollowsHistoryIndexes(t *testing.T) {
	snapshot := appwire.ContextSnapshot{
		PromptSections: []appwire.ContextPrompt{
			{Group: "mode", Kind: "collaboration_mode", Role: "developer", Source: "prompt", Text: "active mode"},
			{Group: "workspace", Kind: "workspace_instructions", Role: "user", Source: "AGENTS.md", Scope: "/repo", Text: "workspace rules"},
		},
		Injections: []appwire.ContextPrompt{
			{Before: 1, Operation: "add", Kind: "stale"},
			{Before: 21, Operation: "replace", Kind: "collaboration_mode", Role: "developer", Source: "prompt"},
			{Before: 22, Operation: "remove", Kind: "tasks", Role: "user", Source: "host"},
		},
		LastPrefix: &appwire.ContextPrefix{Reason: "append", MatchingMessages: 3, PreviousMessages: 3},
		History:    []appwire.ContextMessage{{Role: "assistant", Text: "previous reply"}, {Role: "user", Text: "more work"}}, HistoryTotal: 21,
	}
	report := renderContext(snapshot)
	for _, expected := range []string{
		"Last request prefix · append · 3/3", "Collaboration mode", "active mode", "Workspace instructions", "AGENTS.md · /repo",
		"#20 assistant", "replace · collaboration_mode", "#21 user", "Next request", "remove · tasks",
	} {
		var found bool
		_, report, found = strings.Cut(report, expected)
		if !found {
			t.Fatalf("missing or misplaced %q in context report", expected)
		}
	}
	snapshot.PromptSections = nil
	snapshot.Prompt = []appwire.ContextMessage{{Role: "developer", Text: "legacy prompt"}}
	if !strings.Contains(renderContext(snapshot), "legacy prompt") {
		t.Fatal("context without sections lost legacy prompt")
	}
}

func TestContextReportDistinguishesDisabledBackgroundFromZeroThreshold(t *testing.T) {
	snapshot := appwire.ContextSnapshot{ContextWindow: 10000, CompactionThreshold: 5000}
	if report := renderContext(snapshot); !strings.Contains(report, "background off · blocking > 5000") {
		t.Fatal(report)
	}
	snapshot.BackgroundCompactionThreshold = new(int64)
	if report := renderContext(snapshot); !strings.Contains(report, "background > 0 · blocking > 5000") {
		t.Fatal(report)
	}
}
