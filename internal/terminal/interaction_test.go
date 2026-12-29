package terminal

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"clara/internal/coding"
	"clara/internal/setting"
	session "clara/internal/store/code"
	wire "clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestStructuredQuestionAndLegacyOptions(t *testing.T) {
	for _, input := range []string{
		`{"questions":[{"id":"choice","header":"Display","question":"Is this working?","options":[{"label":"Yes","description":"Works as expected."},{"label":"No","description":"Needs changes."}]}]}`,
		`{"questions":[{"id":"choice","text":"Is this working?","options":["Yes","No"]}]}`,
	} {
		result, err := tool.QuestionTools()[0].Run(t.Context(), model.ToolCall{ID: "call", Input: input})
		if err != nil || result.IsError || !result.StopTurn {
			t.Fatalf("post: %+v %v", result, err)
		}
		batch := tool.CollectQuestions([]model.Message{
			{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "call", ToolName: tool.QuestionTool, Input: input}}},
			{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: "call", Output: model.ToolResultOutputContentText{Text: result.Content}}}},
		})
		request := coding.FormQuestions(*batch)
		form := newQuestionForm(request)
		p := painter{width: 100, height: 24, color: true}
		if rows := strings.Join(form.layout(&p).rows, "\n"); !strings.Contains(rows, "Question 1/1 (1 unanswered)") || !strings.Contains(rows, "1. Yes") || !strings.Contains(rows, "None of the above") {
			t.Fatalf("question layout %q", rows)
		}
		form.key(key{code: "down"})
		form.key(key{code: "tab"})
		form.key(key{code: "paste", text: "Please adjust the layout."})
		for _, width := range []int{100, 34, 18} {
			p.width = width
			for _, row := range form.layout(&p).rows {
				if widthOf(stripStyles(row)) > width {
					t.Fatalf("row exceeds %d cells: %q", width, row)
				}
			}
		}
		if !form.key(key{code: "enter"}) {
			t.Fatal("did not submit answer")
		}
		if form.answers["choice"] != "No\nPlease adjust the layout." {
			t.Fatalf("answers %v", form.answers)
		}
	}
}

func TestQuestionNoteCancellationReturnsToSelection(t *testing.T) {
	for _, cancel := range []string{"tab", "backtab", "escape"} {
		t.Run(cancel, func(t *testing.T) {
			a := testApp(t)
			a.run = &core.Run{ID: "question"}
			request := wire.QuestionSet{Items: []wire.Question{
				{ID: "pick", Text: "Pick a direction", Options: []wire.QuestionOption{{Label: "First"}, {Label: "Second"}}},
			}}
			form := newQuestionForm(request)
			a.question = form
			a.handle(key{code: "down"})
			a.handle(key{code: "tab"})
			view := form.layout(&a.view)
			rows := strings.Join(view.rows, "\n")
			border := "  " + strings.Repeat("─", a.view.width-2)
			if view.cursor == nil || !strings.Contains(rows, border+"\n  ❯ Add notes\n"+border) || !strings.Contains(rows, "tab or esc to clear notes | enter to submit answer") {
				t.Fatalf("missing notes editor or help: %q", rows)
			}
			a.handle(key{code: "paste", text: "discard this"})
			a.handle(key{code: cancel})
			if a.question != form || form.notesMode || form.drafts[0].selected != 1 || form.drafts[0].notes.text != "" {
				t.Fatalf("%s did not return to the same selection", cancel)
			}
			view = form.layout(&a.view)
			if view.cursor != nil || !strings.Contains(strings.Join(view.rows, "\n"), "› 2. Second") {
				t.Fatalf("selection view was not restored: %+v", view)
			}
			a.handle(key{code: "enter"})
			if a.question != nil || form.answers["pick"] != "Second" {
				t.Fatalf("submitted %v", form.answers)
			}
		})
	}
}

func TestNoneOfTheAboveKeepsNotesOpenOnlyAfterEditing(t *testing.T) {
	for _, label := range []string{noneOfTheAbove, "none of the above"} {
		t.Run(label, func(t *testing.T) {
			options := []wire.QuestionOption{{Label: "First"}}
			if label != noneOfTheAbove {
				options = append(options, wire.QuestionOption{Label: label})
			}
			form := newQuestionForm(wire.QuestionSet{Items: []wire.Question{
				{Text: "First question", Options: options},
				{Text: "Second question", Options: []wire.QuestionOption{{Label: "Next"}}},
			}})
			a := &app{question: form, run: &core.Run{ID: "question"}, view: painter{width: 100, height: 24}}
			press := func(code string) { a.handle(key{code: code}) }
			assertNotes := func(open bool) {
				t.Helper()
				view := form.layout(&a.view)
				rows := strings.Join(view.rows, "\n")
				if a.question != form || view.cursor != nil || !strings.Contains(rows, "› 2. "+label) || strings.Contains(rows, "Add notes") != open {
					t.Fatalf("expected selected option with notes open=%t: %q", open, rows)
				}
			}
			press("down")
			assertNotes(false)
			for _, cancel := range []string{"tab", "escape"} {
				press("tab")
				if form.layout(&a.view).cursor == nil {
					t.Fatal("Tab did not focus notes")
				}
				a.handle(key{code: "paste", text: "discard this"})
				press(cancel)
				assertNotes(true)
			}
			press("right")
			if form.index != 1 {
				t.Fatal("open notes blocked navigation to the next question")
			}
			press("left")
			assertNotes(true)
			press("up")
			if rows := strings.Join(form.layout(&a.view).rows, "\n"); strings.Contains(rows, "Add notes") {
				t.Fatalf("notes stayed open on another option: %q", rows)
			}
			a.handle(key{code: "text", text: "2"})
			assertNotes(false)
		})
	}
}

func TestQuestionNumbersAdvanceUntilExplicitSubmit(t *testing.T) {
	options := []wire.QuestionOption{{Label: "A"}, {Label: "B"}}
	q := newQuestionForm(wire.QuestionSet{Items: []wire.Question{
		{ID: "first", Options: options},
		{ID: "second", Options: options},
		{ID: "third", Options: options},
	}})
	q.key(key{code: "right"})
	q.key(key{code: "ctrl-s"})
	if q.key(key{code: "text", text: "1"}) || q.index != 0 {
		t.Fatal("number did not wrap to the earlier unanswered question")
	}
	q.key(key{code: "right"})
	if q.key(key{code: "text", text: "2"}) || q.index != 0 {
		t.Fatal("replacing a skip did not advance past an answered question")
	}
	if q.key(key{code: "text", text: "2"}) || q.index != 0 || q.answers != nil {
		t.Fatal("last choice must wait for explicit submission")
	}
	if !q.key(key{code: "enter"}) || q.answers["first"] != "B" || q.answers["second"] != "B" || q.answers["third"] != "A" {
		t.Fatalf("submitted %v", q.answers)
	}
}

func TestMultipleQuestionsRetainAnswersAndNotes(t *testing.T) {
	request := wire.QuestionSet{Items: []wire.Question{
		{ID: "one", Text: "First", Options: []wire.QuestionOption{{Label: "A"}, {Label: "B"}}},
		{ID: "two", Text: "Second"},
	}}
	q := newQuestionForm(request)
	if q.key(key{code: "text", text: "2"}) || q.index != 1 {
		t.Fatal("number did not advance to the free-text question")
	}
	q.key(key{code: "left"})
	q.key(key{code: "tab"})
	q.key(key{code: "paste", text: "first note"})
	if q.key(key{code: "enter"}) {
		t.Fatal("submitted with unanswered question")
	}
	q.key(key{code: "paste", text: "free answer"})
	q.key(key{code: "tab"})
	q.key(key{code: "left"})
	if q.drafts[0].selected != 1 || q.drafts[0].notes.text != "first note" {
		t.Fatal("lost first question draft")
	}
	if q.key(key{code: "enter"}) {
		t.Fatal("submitted with unanswered question")
	}
	if !q.key(key{code: "enter"}) {
		t.Fatal("did not submit all questions")
	}
	result := q.answers
	if !strings.Contains(result["one"], "first note") || !strings.Contains(result["two"], "free answer") {
		t.Fatalf("answers %v", result)
	}
}

func TestResizeRebuildUsesSourcesAndRetainsQuestionState(t *testing.T) {
	var output bytes.Buffer
	a := &app{ctx: t.Context(), view: painter{output: &output, width: 100, height: 24}}
	a.view.welcome("test", "demo", "/workspace")
	a.view.message("user", "Original prompt with a long line that must reflow when the terminal narrows.")
	a.view.message("assistant", "## Result\nA **long reply** with `code` and [a link](https://example.test).")
	a.question = newQuestionForm(wire.QuestionSet{Items: []wire.Question{{ID: "pick", Text: "Resize question", Options: []wire.QuestionOption{{Label: "First", Description: "A long option description that wraps."}, {Label: "Second"}}}}})
	a.question.key(key{code: "down"})
	for _, width := range []int{100, 44, 27, 80} {
		output.Reset()
		a.view.width = width
		a.reflow = true
		if err := a.draw(); err != nil {
			t.Fatal(err)
		}
		current := output.String()
		if strings.Count(current, "Resize question") != 1 {
			t.Fatalf("repeated transient question at width %d: %q", width, current)
		}
		if strings.Count(current, "Original prompt") != 1 {
			t.Fatal("history duplicated during rebuild")
		}
		if a.question.drafts[0].selected != 1 {
			t.Fatal("resize lost selection")
		}
		if len(a.view.history) != 2 {
			t.Fatal("transient question entered history")
		}
		for _, line := range a.question.layout(&a.view).rows {
			if widthOf(stripStyles(line)) > width {
				t.Fatalf("overflow at %d: %q", width, line)
			}
		}
	}
	a.question = nil
	a.reflow = true
	output.Reset()
	if err := a.draw(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), "Resize question") {
		t.Fatal("dismissed question entered rebuilt history")
	}
}

func testApp(t *testing.T) *app {
	t.Helper()
	space, err := coding.ResolveWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host := coding.Host{Config: setting.Config{Home: t.TempDir(), DefaultModel: "demo", Models: map[string]setting.Model{"demo": {ID: "demo", ContextWindow: 1_048_576}}},
		Models: func(context.Context, string) (model.LanguageModel, error) { return coding.DemoModel{}, nil }}
	store := session.NewDraft(host.Config.Home, session.Meta{Project: space.Root, Cwd: space.Cwd, Model: "demo"})
	conversation, err := host.Open(t.Context(), space, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := &app{ctx: t.Context(), host: host, space: space, conv: conversation, options: Options{Workspace: space, Version: "test"},
		mode: prompt.Execute, promptTip: PromptTips(setting.TUI{})[0], view: painter{output: io.Discard, width: 140, height: 24}, historyAt: -1}
	t.Cleanup(func() { a.conv.Close() })
	return a
}

func TestCommandMenuAndClearKeepSavedSession(t *testing.T) {
	a := testApp(t)
	a.editor.replace("/")
	if got := a.menuMatches(); len(got) == 0 || got[0].name != "/model" {
		t.Fatalf("menu %v", got)
	}
	a.handle(key{code: "down"})
	a.handle(key{code: "tab"})
	if a.editor.text != "/status" {
		t.Fatalf("completion %q", a.editor.text)
	}
	a.editor.replace("/res")
	matches := a.menuMatches()
	if len(matches) != 1 || matches[0].name != "/resume" {
		t.Fatalf("filter %v", matches)
	}
	a.handle(key{code: "escape"})
	if len(a.menuMatches()) != 0 || a.editor.text != "/res" {
		t.Fatal("escape did not preserve command draft")
	}
	run, err := a.conv.Start(t.Context(), prompt.Execute, "Saved message", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.editor.replace("/clear")
	parent := a.conv.Session.ID()
	a.handle(key{code: "enter"})
	result := <-a.op
	a.stopOp()
	a.op = nil
	if result.err != nil {
		t.Fatal(result.err)
	}
	if err := a.install(result); err != nil {
		t.Fatal(err)
	}
	if a.conv.Session.ID() == parent || a.conv.Store.TurnCount() != 0 {
		t.Fatal("clear did not create a new session")
	}
	found, err := session.List(a.host.Config.Home, a.space.Root)
	if err != nil || len(found) != 1 || found[0].ID != parent {
		t.Fatalf("expected only the saved conversation: %+v %v", found, err)
	}
}

func TestContextLabelUsesCompactedEstimateUntilNextResponse(t *testing.T) {
	a := testApp(t)
	run := func(input string) {
		t.Helper()
		active, err := a.conv.Start(t.Context(), prompt.Execute, input, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := active.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	run("first")
	run("second")
	if err := a.conv.Compact(t.Context()); err != nil {
		t.Fatal(err)
	}
	if label := a.contextLabel(); !strings.HasPrefix(label, "≈") || !strings.Contains(label, "/1.05M (") {
		t.Fatalf("compacted context label %q", label)
	}
	run("third")
	if label := a.contextLabel(); label != "15/1.05M (0%)" {
		t.Fatalf("provider context label %q", label)
	}
}

func TestContextAndRightAlignedMode(t *testing.T) {
	if got := (setting.Model{ContextWindow: 1_048_576}).WindowTokens(); got != 1048576 {
		t.Fatalf("window %d", got)
	}
	for count, expected := range map[int64]string{996147: "996K", 11300: "11.3K", 1000000: "1M", 1048576: "1.05M"} {
		if got := tokenCount(count); got != expected {
			t.Fatalf("%d formatted as %q", count, got)
		}
	}
	if contextPercent(11300, 996147) != 0 || contextPercent(504073, 996147) != 50 {
		t.Fatal("baseline context percentage differs from Codex")
	}
	a := testApp(t)
	run, err := a.conv.Start(t.Context(), prompt.Execute, "hello", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if label := a.contextLabel(); label != "15/1.05M (0%)" {
		t.Fatalf("context %q", label)
	}
	a.mode = prompt.Plan
	line := stripStyles(a.statusLine())
	if !strings.HasSuffix(line, "Plan mode (Shift+Tab to cycle)") || widthOf(line) != a.view.width {
		t.Fatalf("mode not right aligned: %q", line)
	}
	if err := a.conv.Store.InvalidateContext(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.contextLabel(), "unknown") {
		t.Fatal("invalidated context still reported as known")
	}
}

func TestLateInputStartsTheNextTurn(t *testing.T) {
	a := testApp(t)
	run, err := a.conv.Start(t.Context(), prompt.Execute, "initial", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.run = run
	a.stopRun = func() {}
	a.steer("late instruction", false)
	if len(a.pendingInput) != 1 {
		t.Fatal("late input was not retained")
	}
	a.onRunEvent(runEvent{done: true})
	if a.run == nil || a.run == run {
		t.Fatal("late input did not start a new run")
	}
	if _, err := a.run.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	turns, err := a.conv.Store.Turns()
	if err != nil || len(turns) != 2 || turns[1].Prompt != "late instruction" {
		t.Fatalf("late turn %+v %v", turns, err)
	}
}

func TestMarkdownPreservesCodeAndFormatsLinks(t *testing.T) {
	p := painter{width: 50, height: 20, color: true}
	rows := p.markdownRows("## Heading\nA **bold** word and `code`.\n[label](https://example.test)\n```go\nfmt.Println(\"x\")\n```", 48)
	text := stripStyles(strings.Join(rows, "\n"))
	for _, expected := range []string{"Heading", "bold", "code", "label (https://example.test)", "fmt.Println(\"x\")"} {
		if !strings.Contains(text, expected) {
			t.Fatalf("missing %q from %q", expected, text)
		}
	}
	if strings.Contains(text, "**bold**") || strings.Contains(text, "## Heading") {
		t.Fatalf("markdown markers retained: %q", text)
	}
	for _, row := range rows {
		if widthOf(stripStyles(row)) > 48 {
			t.Fatalf("markdown overflow %q", row)
		}
	}
}

func TestMultilineCursorPreservesDisplayColumn(t *testing.T) {
	var input editor
	input.replace("你好abcd\nx\n12345678")
	input.at = len("你好abcd")
	input.vertical(1, 20)
	if input.at != len("你好abcd\nx") {
		t.Fatalf("short row cursor %d", input.at)
	}
	input.vertical(1, 20)
	if input.at != len(input.text) {
		t.Fatalf("display column lost: %d", input.at)
	}
	input.vertical(-1, 20)
	input.vertical(-1, 20)
	if input.at != len("你好abcd") {
		t.Fatalf("return column %d", input.at)
	}
	input.key(key{code: "left"})
	input.vertical(1, 20)
	input.vertical(1, 20)
	if got := input.text[input.at:]; got != "8" {
		t.Fatalf("horizontal move did not reset column: %q", got)
	}
}
