package terminal

import (
	"strings"
	"testing"

	"clara/pkg/core/prompt"
)

func TestSkillDraftEditCancelAndEnable(t *testing.T) {
	a := testApp(t)
	run, err := a.conv.Start(t.Context(), prompt.Execute, "Inspect the report", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.skillsMenu()
	a.handle(key{code: "text", text: "3"})
	p := awaitPicker(t, a)
	if p.kind != "workflow" || len(p.items) != 1 {
		t.Fatalf("completed turns: %+v", p)
	}
	press := func(code string) { a.handle(key{code: code}) }
	press("enter")
	awaitPicker(t, a)
	press("ctrl-u")
	a.handle(key{code: "paste", text: "review-report"})
	press("tab")
	press("tab")
	if !strings.Contains(strings.Join(a.skillEditLayout().rows, " "), "Inspect the report") {
		t.Fatal("missing source text in draft")
	}
	press("enter")
	press("enter")
	if a.picker.kind != "skill-preview" || !strings.Contains(strings.Join(a.previewRows(), " "), "review-report") {
		t.Fatal("missing edited preview")
	}
	press("escape")
	press("escape")
	if all, err := a.conv.ManageSkills(t.Context()); err != nil || len(all) != 0 {
		t.Fatalf("preview created skill %+v, %v", all, err)
	}
	press("enter")
	press("down")
	press("enter")
	press("enter")
	awaitPicker(t, a)
	if all, err := a.conv.Skills(t.Context()); err != nil || len(all) > 0 {
		t.Fatalf("save enabled skill %+v, %v", all, err)
	}
	press("down")
	press("enter")
	if all, err := a.conv.Skills(t.Context()); err != nil || len(all) != 1 || all[0].Name != "review-report" {
		t.Fatalf("activation failed %+v, %v", all, err)
	}
}
