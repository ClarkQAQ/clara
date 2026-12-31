package terminal

import (
	"strings"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
)

func TestSelectedSkillHighlightAndAtomicEditing(t *testing.T) {
	a := testApp(t)
	terminalSkill(t, a, "alpha", "First skill")
	a.view.Color = true
	a.editor.replace("前面 $al 后面")
	a.editor.at = len("前面 $al")
	a.handle(tui.Key{Code: "enter"})
	if len(a.editor.skills) != 1 {
		t.Fatal("selection did not create an atomic skill")
	}
	rows := strings.Join(a.pane().Rows, "\n")
	if !strings.Contains(rows, tui.Accent+"$alpha"+tui.Reset) {
		t.Fatal("selected skill is not highlighted", rows)
	}
	a.editor.at = len("前面 $alpha")
	if a.skillMatches() {
		t.Fatal("selected skill reopened completion")
	}
	a.handle(tui.Key{Code: "left"})
	if a.editor.at != len("前面 ") {
		t.Fatal("cursor entered skill token", a.editor.at)
	}
	a.handle(tui.Key{Code: "right"})
	if a.editor.at != len("前面 $alpha") {
		t.Fatal("cursor did not jump past skill token", a.editor.at)
	}
	a.handle(tui.Key{Code: "backspace"})
	if a.editor.text != "前面  后面" || len(a.editor.skills) != 0 {
		t.Fatal("backspace partially removed skill", a.editor.text)
	}
	a.editor.at = len("前面 ")
	a.editor.insertSkill("alpha")
	a.editor.at = len("前面 ")
	a.editor.key(tui.Key{Code: "delete"})
	if strings.Contains(a.editor.text, "alpha") || len(a.editor.skills) != 0 {
		t.Fatal("forward deletion left skill fragments", a.editor.text)
	}
}

func TestSubmittedSkillKeepsComposerHighlight(t *testing.T) {
	a := testApp(t)
	terminalSkill(t, a, "git-commit", "Commit changes")
	a.view.Color = true
	a.editor.replace("  前面 $git")
	a.handle(tui.Key{Code: "enter"})
	a.handle(tui.Key{Code: "text", Text: "qwq $HOME $git-commit-extra [Image #1]"})
	a.handle(tui.Key{Code: "enter"})
	finishGoalViewTurn(t, a)

	const prompt = "前面 $git-commit qwq $HOME $git-commit-extra [Image #1]"
	const styled = "前面 " + tui.Accent + "$git-commit" + tui.Reset + " qwq $HOME $git-commit-extra [Image #1]"
	if out := a.view.Buffer.String(); !strings.Contains(out, styled) || strings.Count(out, tui.Accent+"$git-commit") != 1 {
		t.Fatalf("unexpected submitted skill or assistant echo: %q", out)
	}
	if a.view.history[0].Text != prompt {
		t.Fatalf("highlight changed the stored prompt: %q", a.view.history[0].Text)
	}
	a.view.Width = 12
	a.view.rebuild()
	if out := a.view.Buffer.String(); !strings.Contains(out, tui.Accent+"$git-"+tui.Reset+"\r\n  "+tui.Accent+"commit"+tui.Reset) {
		t.Fatalf("wrapped skill lost its highlight: %q", out)
	}
	a.view.Color = false
	a.view.Width = 100
	if got := a.view.cellRows(a.view.history[0])[0]; got != "❯ "+prompt {
		t.Fatalf("plain prompt: %q", got)
	}
}

func TestSkillsMoveWithImagesAndRestoredDrafts(t *testing.T) {
	a := testApp(t)
	terminalSkill(t, a, "alpha", "First skill")
	a.editor.insertImage(session.Attachment{})
	a.editor.insert(" ")
	a.editor.insertSkill("alpha")
	for range 10 {
		a.editor.insertImage(session.Attachment{})
	}
	a.syncDraftImages()
	a.editor.at = 0
	a.editor.key(tui.Key{Code: "delete"})
	a.syncDraftImages()
	span := a.editor.skills[0]
	if a.editor.text[span.Start:span.End] != "$alpha" {
		t.Fatal("image renumbering displaced skill", a.editor.text, span)
	}
	a.editor.at = 0
	a.editor.insert("你好 ")
	span = a.editor.skills[0]
	if a.editor.text[span.Start:span.End] != "$alpha" {
		t.Fatal("text insertion displaced skill")
	}
	text := a.editor.text
	items := a.editor.imageAttachments()
	a.setDraft(text, items)
	if len(a.editor.skills) != 1 {
		t.Fatal("restored draft lost skill token", a.editor.text)
	}
	var appended editor
	appended.insertSkill("alpha")
	a.editor.appendDraft(appended)
	if len(a.editor.skills) != 2 {
		t.Fatal("appending draft lost skill tokens")
	}
	for _, span := range a.editor.skills {
		if a.editor.text[span.Start:span.End] != "$alpha" {
			t.Fatal("merged draft has wrong span", span)
		}
	}
	a.editor.replace("plain")
	if len(a.editor.skills) != 0 {
		t.Fatal("replace retained stale skills")
	}
}
