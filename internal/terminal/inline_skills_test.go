package terminal

import (
	"strings"
	"testing"

	session "clara/internal/store/code"
)

func TestSelectedSkillHighlightAndAtomicEditing(t *testing.T) {
	a := testApp(t)
	terminalSkill(t, a, "alpha", "First skill")
	a.view.color = true
	a.editor.replace("前面 $al 后面")
	a.editor.at = len("前面 $al")
	a.handle(key{code: "enter"})
	if len(a.editor.skills) != 1 {
		t.Fatal("selection did not create an atomic skill")
	}
	rows := strings.Join(a.pane().rows, "\n")
	if !strings.Contains(rows, accent+"$alpha"+reset) {
		t.Fatal("selected skill is not highlighted", rows)
	}
	a.editor.at = len("前面 $alpha")
	if a.skillMatches() {
		t.Fatal("selected skill reopened completion")
	}
	a.handle(key{code: "left"})
	if a.editor.at != len("前面 ") {
		t.Fatal("cursor entered skill token", a.editor.at)
	}
	a.handle(key{code: "right"})
	if a.editor.at != len("前面 $alpha") {
		t.Fatal("cursor did not jump past skill token", a.editor.at)
	}
	a.handle(key{code: "backspace"})
	if a.editor.text != "前面  后面" || len(a.editor.skills) != 0 {
		t.Fatal("backspace partially removed skill", a.editor.text)
	}
	a.editor.at = len("前面 ")
	a.editor.insertSkill("alpha")
	a.editor.at = len("前面 ")
	a.editor.key(key{code: "delete"})
	if strings.Contains(a.editor.text, "alpha") || len(a.editor.skills) != 0 {
		t.Fatal("forward deletion left skill fragments", a.editor.text)
	}
}

func TestSubmittedSkillKeepsComposerHighlight(t *testing.T) {
	a := testApp(t)
	terminalSkill(t, a, "git-commit", "Commit changes")
	a.view.color = true
	a.editor.replace("  前面 $git")
	a.handle(key{code: "enter"})
	a.handle(key{code: "text", text: "qwq $HOME $git-commit-extra [Image #1]"})
	a.handle(key{code: "enter"})
	finishGoalViewTurn(t, a)

	const prompt = "前面 $git-commit qwq $HOME $git-commit-extra [Image #1]"
	const styled = "前面 " + accent + "$git-commit" + reset + " qwq $HOME $git-commit-extra [Image #1]"
	if out := a.view.buf.String(); !strings.Contains(out, styled) || strings.Count(out, accent+"$git-commit") != 1 {
		t.Fatalf("unexpected submitted skill or assistant echo: %q", out)
	}
	if a.view.history[0].Text != prompt {
		t.Fatalf("highlight changed the stored prompt: %q", a.view.history[0].Text)
	}
	a.view.width = 12
	a.view.rebuild()
	if out := a.view.buf.String(); !strings.Contains(out, accent+"$git-"+reset+"\r\n  "+accent+"commit"+reset) {
		t.Fatalf("wrapped skill lost its highlight: %q", out)
	}
	a.view.color = false
	a.view.width = 100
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
	a.editor.key(key{code: "delete"})
	a.syncDraftImages()
	span := a.editor.skills[0]
	if a.editor.text[span.start:span.end] != "$alpha" {
		t.Fatal("image renumbering displaced skill", a.editor.text, span)
	}
	a.editor.at = 0
	a.editor.insert("你好 ")
	span = a.editor.skills[0]
	if a.editor.text[span.start:span.end] != "$alpha" {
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
		if a.editor.text[span.start:span.end] != "$alpha" {
			t.Fatal("merged draft has wrong span", span)
		}
	}
	a.editor.replace("plain")
	if len(a.editor.skills) != 0 {
		t.Fatal("replace retained stale skills")
	}
}
