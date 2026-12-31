package terminal

import (
	"strings"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/appwire"
	"clara/pkg/core/prompt"
	"clara/pkg/tui"
)

func awaitPicker(t *testing.T, a *app) *picker {
	t.Helper()
	if a.op == nil {
		t.Fatal("no operation")
	}
	result := <-a.op
	a.op = nil
	a.stopOp()
	if result.err != nil || result.picker == nil {
		t.Fatalf("picker result: %+v", result)
	}
	if result.search != nil {
		a.historySearch = *result.search
	}
	a.picker = result.picker
	return a.picker
}

func TestSearchReadsOriginalAndReturnsToSelection(t *testing.T) {
	a := testApp(t)
	for _, text := range []string{"标记 once 标记 twice", "Corrected decision"} {
		run, err := a.conv.Start(t.Context(), prompt.Execute, text)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := run.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	a.searchConversations("标记")
	results := awaitPicker(t, a)
	if len(results.matches) != 4 {
		t.Fatalf("missing hits: %+v", results.matches)
	}
	a.handle(tui.Key{Code: "end"})
	a.handle(tui.Key{Code: "enter"})
	if p := awaitPicker(t, a); p.message == nil || p.message.Message.Role != "assistant" || !strings.Contains(strings.Join(a.previewRows(), " "), "once 标记 twice") {
		t.Fatalf("missing original: %+v", p)
	}
	a.handle(tui.Key{Code: "right"})
	if p := awaitPicker(t, a); p.message.Message.Text != "Corrected decision" {
		t.Fatalf("wrong next message: %+v", p.message)
	}
	a.handle(tui.Key{Code: "escape"})
	if a.picker != results || results.selected != 3 {
		t.Fatal("lost the selected search result")
	}
}

func TestResumePrioritizesPendingWork(t *testing.T) {
	active := session.Meta{Questions: &appwire.QuestionCounts{Blocking: 2, Async: 3}, PendingPlan: &session.Plan{}}
	deferable := session.Meta{Questions: &appwire.QuestionCounts{Async: 1}}
	done := session.Meta{Questions: &appwire.QuestionCounts{}}
	if resumePriority(active) >= resumePriority(deferable) || resumePriority(deferable) >= resumePriority(done) {
		t.Fatal("pending items lost priority")
	}
	if !strings.Contains(resumeTitle(active), "Plan approval · 2 blocking · 3 async") ||
		!strings.Contains(resumeTitle(session.Meta{}), "Questions unknown") || strings.Contains(resumeTitle(done), "unknown") {
		t.Fatal("incorrect resume summary")
	}
}
