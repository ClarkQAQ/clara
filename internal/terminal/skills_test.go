package terminal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clara/pkg/tui"
)

func terminalSkill(t *testing.T, a *app, name, description string) {
	t.Helper()
	path := filepath.Join(a.space.Cwd, ".clara", "skills", name)
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: "+description+"\n---\nFollow this workflow."), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSkillMentionSelectionPreservesSurroundingText(t *testing.T) {
	a := testApp(t)
	terminalSkill(t, a, "alpha", "First skill")
	terminalSkill(t, a, "beta", "Second skill")
	a.editor.replace("前面 $al 后面")
	a.editor.at = len("前面 $al")
	if !a.skillMatches() || len(a.skillMenu.matches) != 1 || a.skillMenu.matches[0].Name != "alpha" {
		t.Fatal("mention not filtered")
	}
	pane := a.pane()
	if pane.Cursor == nil || !strings.Contains(strings.Join(pane.Rows, "\n"), "[Skill] First skill") {
		t.Fatal("skill menu lost cursor or description", pane)
	}
	a.handle(tui.Key{Code: "enter"})
	if a.editor.text != "前面 $alpha 后面" || a.run != nil {
		t.Fatal("selection submitted or damaged surrounding text", a.editor.text)
	}
	a.editor.replace("$b")
	a.handle(tui.Key{Code: "escape"})
	if a.skillMatches() {
		t.Fatal("Escape did not dismiss mention menu")
	}
	a.handle(tui.Key{Code: "text", Text: "e"})
	if !a.skillMatches() {
		t.Fatal("editing did not reopen menu")
	}
	a.handle(tui.Key{Code: "tab"})
	if a.editor.text != "$beta " {
		t.Fatal(a.editor.text)
	}
	for _, text := range []string{"$HOME", "${HOME}", "$(pwd)", "cost$alpha", "$$"} {
		a.editor.replace(text)
		if a.skillMatches() {
			t.Fatal("shell or ordinary text opened skill menu", text)
		}
	}
}

func TestSkillsManagementMenuToggleAndDraft(t *testing.T) {
	a := testApp(t)
	terminalSkill(t, a, "alpha", "First skill")
	terminalSkill(t, a, "beta", "Second skill")
	a.editor.replace("keep draft")
	a.skillsMenu()
	rows := strings.Join(a.pane().Rows, "\n")
	if len(a.picker.items) != 2 || !strings.Contains(rows, "List skills") || !strings.Contains(rows, "Enable/Disable Skills") || !strings.Contains(rows, "Tip: press $") || a.pane().Cursor != nil {
		t.Fatal("management menu mismatch", rows)
	}
	a.handle(tui.Key{Code: "text", Text: "3"})
	if a.picker.kind != "skills" || a.picker.selected != 0 {
		t.Fatal("unknown action changed the skills menu")
	}
	a.handle(tui.Key{Code: "text", Text: "2"})
	if a.picker.kind != "skill-toggle" || a.pane().Cursor == nil {
		t.Fatal("toggle search must have a real cursor")
	}
	a.handle(tui.Key{Code: "text", Text: "beta"})
	a.handle(tui.Key{Code: "text", Text: " "})
	skills, err := a.conv.Skills(t.Context())
	if err != nil || len(skills) != 1 || skills[0].Name != "alpha" {
		t.Fatal("toggle did not affect catalog", skills, err)
	}
	a.handle(tui.Key{Code: "escape"})
	if a.picker.kind != "skills" {
		t.Fatal("toggle back did not return to management menu")
	}
	a.handle(tui.Key{Code: "escape"})
	if a.editor.text != "keep draft" {
		t.Fatal("manager discarded draft", a.editor.text)
	}
	a.editor.replace("$")
	if !a.skillMatches() || len(a.skillMenu.matches) != 1 {
		t.Fatal("disabled skill is still offered")
	}
	a.handle(tui.Key{Code: "escape"})
	a.editor.replace("")
	a.skillsMenu()
	a.handle(tui.Key{Code: "enter"})
	if a.picker != nil || a.editor.text != "$" || !a.skillMatches() {
		t.Fatal("List skills did not open inline mention menu")
	}
	if len(a.view.history) != 0 {
		t.Fatal("transient skills UI leaked into history")
	}
}

func TestSkillLayoutsRespectResizeAndKeepInputCursor(t *testing.T) {
	a := testApp(t)
	terminalSkill(t, a, "long_skill_name", "A long description for narrow terminals")
	for _, width := range []int{8, 24, 60, 120} {
		for _, height := range []int{1, 3, 8, 24} {
			a.view.Width, a.view.Height = width, height
			a.picker = nil
			a.editor.replace("$")
			pane := a.pane().Slice(0, height)
			for _, row := range pane.Rows {
				if tui.Width(row) > width {
					t.Fatalf("menu exceeds width %d: %q", width, row)
				}
			}
			if pane.Cursor == nil {
				t.Fatal("mention cursor was clipped", width, height)
			}
			a.manageSkills()
			pane = a.pane().Slice(0, height)
			for _, row := range pane.Rows {
				if tui.Width(row) > width {
					t.Fatalf("manager exceeds width %d: %q", width, row)
				}
			}
			if pane.Cursor == nil {
				t.Fatal("search cursor was clipped", width, height)
			}
		}
	}
}
