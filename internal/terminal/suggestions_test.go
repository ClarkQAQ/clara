package terminal

import (
	"slices"
	"strings"
	"testing"

	"clara/internal/setting"
	session "clara/internal/store/code"
)

func TestPromptTipsUseComposerBindings(t *testing.T) {
	keys := map[string]string{"history_search": "ctrl-f"}
	tui := setting.TUI{Keymap: map[string]map[string]string{"composer": keys}}
	if !slices.Contains(PromptTips(tui), "Tip · Ctrl+F searches input history") {
		t.Fatal("missing remapped history shortcut")
	}
	delete(keys, "history_search")
	keys["newline"] = "ctrl-r"
	tips := strings.Join(PromptTips(tui), "\n")
	if strings.Contains(tips, "searches input history") || !strings.Contains(tips, "Ctrl+R inserts a line break") {
		t.Fatal("tip advertised an unavailable shortcut")
	}
}

func TestSuggestionProgress(t *testing.T) {
	a := testApp(t)
	a.host.Config.TUI.Animations = new(false)
	a.configureUI()
	a.view.color = true
	tip := a.promptTip
	initial := a.pane()
	a.suggestionResult = make(chan string, 1)
	waiting := a.pane()
	row := waiting.rows[waiting.cursor.row]
	if *initial.cursor != *waiting.cursor || !strings.Contains(row, dim+"• Predicting…"+reset) ||
		!strings.Contains(waiting.rows[len(waiting.rows)-1], "Ready") || a.promptTip != tip {
		t.Fatalf("unexpected static prediction state: %+v", waiting)
	}
	press := func(code string) { a.handle(key{code: code}) }
	press("tab")
	press("enter")
	if !a.predicting() || a.run != nil || a.editor.text != "" {
		t.Fatal("progress became an editable or submitted suggestion")
	}
	a.handle(key{code: "text", text: "/pl"})
	if a.predicting() || strings.Contains(strings.Join(a.pane().rows, "\n"), "Predicting") {
		t.Fatal("progress covered the command menu")
	}
	press("tab")
	if a.editor.text != "/plan " {
		t.Fatal("progress took precedence over command completion")
	}
	press("ctrl-u")
	if !a.predicting() {
		t.Fatal("missing progress after clearing the draft")
	}
	press("escape")
	if a.primed || a.suggestionResult != nil || a.pane().rows[initial.cursor.row] != initial.rows[initial.cursor.row] {
		t.Fatal("cancellation did not restore the original tip")
	}
	a.suggestionResult = make(chan string, 1)
	a.submit("/model swarm")
	if a.suggestionResult != nil || !strings.Contains(a.pane().rows[initial.cursor.row], tip) {
		t.Fatal("progress survived a runtime change")
	}
}

func TestSuggestionPrefixAndDraft(t *testing.T) {
	a := testApp(t)
	press := func(code string) { a.handle(key{code: code}) }
	press("tab")
	press("enter")
	if a.editor.text != "" || a.run != nil {
		t.Fatal("static tip became input")
	}
	a.view.color = true
	a.suggestion = "补上👨‍👩‍👧‍👦回归测试"
	press("enter")
	if a.run != nil || a.editor.text != "" {
		t.Fatal("Enter submitted ghost text")
	}
	a.handle(key{code: "paste", text: "补上👨‍👩‍👧‍👦"})
	if a.suggestionSuffix() != "回归测试" {
		t.Fatal("non-ASCII prefix not recognized")
	}
	for _, width := range []int{1, 4, 7, 8, 9, 15, 64} {
		a.view.width = width
		with := a.pane()
		without := a.view.inputBox(a.editor, a.promptTip, "", 7, 2)
		if *with.cursor != *without.cursor {
			t.Fatalf("width %d displaced cursor %+v -> %+v", width, without.cursor, with.cursor)
		}
		for _, line := range with.rows {
			if widthOf(stripStyles(line)) > width {
				t.Fatalf("overflow at width %d: %q", width, line)
			}
		}
	}
	if text := strings.Join(a.pane().rows, "\n"); !strings.Contains(text, "补上👨‍👩‍👧‍👦"+dim+"回归测试"+reset) {
		t.Fatal(text)
	}
	press("left")
	press("tab")
	if a.suggestionSuffix() != "" || a.editor.text != "补上👨‍👩‍👧‍👦" {
		t.Fatal("accepted away from draft end")
	}
	press("right")
	a.handle(key{code: "text", text: "文"})
	if a.suggestionSuffix() != "" {
		t.Fatal("suffix visible after mismatch")
	}
	press("backspace")
	if a.suggestionSuffix() != "回归测试" {
		t.Fatal("did not restore local match")
	}
	a.host.Config.TUI.Keymap = map[string]map[string]string{"composer": {"complete_command": "ctrl-t", "cancel": "ctrl-p"}}
	press("tab")
	if a.suggestionSuffix() != "回归测试" {
		t.Fatal("reserved Tab accepted suggestion")
	}
	press("ctrl-t")
	if a.editor.text != "补上👨‍👩‍👧‍👦回归测试" || a.run != nil || a.suggestion != "" {
		t.Fatal("acceptance lost text or sent it")
	}
	a.editor.replace("补上")
	a.suggestion = "补上回归测试"
	press("ctrl-p")
	if a.suggestion != "" || a.editor.text != "补上" || a.primed {
		t.Fatal("dismissal changed draft or entered rewind")
	}
	a.suggestion = "补上回归测试"
	press("enter")
	finishGoalViewTurn(t, a)
	turn, err := a.conv.Store.ReadTurn(0)
	if err != nil || turn.Prompt != "补上" {
		t.Fatalf("submitted unaccepted text: %q %v", turn.Prompt, err)
	}
}

func TestSuggestionInputPrecedence(t *testing.T) {
	a := testApp(t)
	terminalSkill(t, a, "alpha", "First skill")
	press := func(code string) { a.handle(key{code: code}) }
	a.suggestion = "/plan continue"
	a.editor.replace("/pl")
	press("tab")
	if a.editor.text != "/plan " {
		t.Fatal("suggestion took precedence over command")
	}
	a.suggestion = "$alpha explain"
	a.editor.replace("$al")
	press("tab")
	if a.editor.text != "$alpha " {
		t.Fatal("suggestion took precedence over skill")
	}
	a.editor.replace("")
	a.editor.insertImage(session.Attachment{Filename: "one.png"})
	a.suggestion = "[Image #1] inspect"
	press("tab")
	if a.editor.text != "[Image #1]" {
		t.Fatal("accepted suggestion with attachment")
	}
	a.editor.replace("")
	a.suggestion = "next"
	press("backtab")
	if a.suggestion != "" {
		t.Fatal("suggestion survived mode change")
	}
	a.suggestionResult = make(chan string, 1)
	press("escape")
	if a.suggestionResult != nil || a.primed {
		t.Fatal("escape failed to dismiss pending suggestion")
	}
}
