package terminal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clara/internal/selected/settings/code"
	"clara/pkg/tui"
)

func TestConfigPickerEditsSavedPreferences(t *testing.T) {
	a := testApp(t)
	a.submit("/config")
	if p := a.picker; p == nil || p.config.editor.Project || p.items[0].description != "Default (On)" {
		t.Fatalf("global settings not opened: %+v", p)
	}
	press := func(code string) { a.handle(tui.Key{Code: code}) }
	press("enter")
	press("end")
	press("enter")
	p := awaitPicker(t, a)
	if p.items[0].description != "Off" || a.host.Config.TUI.PromptSuggestions != nil {
		t.Fatalf("setting not saved or current session mutated: %+v", p.items[0])
	}
	press("enter")
	if a.picker.selected != 2 || a.picker.items[0].label != "Default (On)" {
		t.Fatal("saved preference not selected")
	}
	press("escape")
	press("tab")
	if p := a.picker; p == nil || !p.config.editor.Project || p.items[0].description != "Inherit (Off)" {
		t.Fatalf("incorrect project inheritance: %+v", p)
	}
	press("enter")
	press("down")
	press("enter")
	awaitPicker(t, a)
	check := func(project bool, want any) {
		t.Helper()
		editor, err := setting.OpenEditor(t.Context(), a.host.Config.Home, a.space.Cwd, project)
		if err != nil {
			t.Fatal(err)
		}
		got, set, err := editor.Get("tui.prompt_suggestions")
		if err != nil || set != (want != nil) || got != want {
			t.Fatalf("project=%t got %v set=%t want %v: %v", project, got, set, want, err)
		}
	}
	check(false, false)
	check(true, true)
	press("enter")
	if a.picker.selected != 1 || a.picker.items[0].label != "Inherit (Off)" {
		t.Fatal("project override hid the inherited value")
	}
	press("home")
	press("enter")
	if got := awaitPicker(t, a).items[0].description; got != "Inherit (Off)" {
		t.Fatalf("after clearing project override: %q", got)
	}
	check(true, nil)
	check(false, false)
	press("tab")
	if a.picker.config.editor.Project || a.picker.items[0].description != "Off" {
		t.Fatal("Tab did not return to the global settings")
	}
	if a.handle(tui.Key{Code: "escape"}) || a.picker != nil {
		t.Fatal("leaving /config should return to the conversation")
	}
}

func TestConfigPickerFallbackLabels(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	check := func(project bool, source string, want []string) {
		t.Helper()
		editor, err := setting.OpenEditor(t.Context(), home, cwd, project)
		if err != nil {
			t.Fatal(err)
		}
		p, err := configPicker(editor)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.items) != len(want) {
			t.Fatalf("unexpected preferences: %v", p.items)
		}
		for i, value := range want {
			p.selected = i
			label := source + " (" + value + ")"
			if got := p.items[i].description; got != label {
				t.Errorf("%s: got %q, want %q", p.items[i].label, got, label)
			}
			if got := p.configValues().items[0].label; got != label+" · current" {
				t.Errorf("%s reset option: %q", p.items[i].label, got)
			}
		}
	}
	defaults := []string{"On", "On", "On", "Standard", "Auto", "On", "On", "On", "Off", "1000"}
	check(false, "Default", defaults)
	check(true, "Inherit", defaults)
	body := `{"default_plan_mode":false,"runtime_mode":"persistent",
		"tui":{"color":"never","animations":false,"expand_steps":true,"pager_lines":2345}}`
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	check(true, "Inherit", []string{"On", "Off", "On", "Persistent", "Never", "On", "Off", "On", "On", "2345"})
}

func TestConfigPagerLines(t *testing.T) {
	a := testApp(t)
	a.submit("/config")
	press := func(code string) { a.handle(tui.Key{Code: code}) }
	typeValue := func(text string) { a.handle(tui.Key{Code: "text", Text: text}) }
	save := func(label string, want int) {
		t.Helper()
		press("enter")
		if a.op == nil {
			t.Fatal("expected save")
		}
		result := <-a.op
		a.stopOp()
		a.op = nil
		if result.err != nil || result.picker == nil {
			t.Fatalf("save failed: %+v", result)
		}
		a.applyPicker(result)
		if got := a.picker.items[a.picker.selected].description; got != label || a.pagerPageSize() != want {
			t.Fatalf("saved %q active %d, want %q active %d", got, a.pagerPageSize(), label, want)
		}
	}
	press("end")
	if got := a.picker.items[a.picker.selected]; got.label != "Transcript page lines" || got.description != "Default (1000)" {
		t.Fatalf("unexpected last preference: %+v", got)
	}
	press("enter")
	press("down")
	for _, invalid := range []string{"", "0", "-1", "3.5", "abc", "9999999999999999999999"} {
		typeValue(invalid)
		press("enter")
		panel := a.pane()
		if a.op != nil || panel.Cursor == nil || !strings.Contains(strings.Join(panel.Rows, " "), "Enter a positive integer") {
			t.Fatalf("invalid value %q: %v", invalid, panel.Rows)
		}
	}
	typeValue("99")
	press("tab")
	if p := a.picker; !p.config.editor.Project || p.selected != 0 || p.number.draft.text != "" {
		t.Fatalf("draft persisted on scope change: %+v", p)
	}
	press("backtab")
	a.handle(tui.Key{Code: "paste", Text: " 1200\n"})
	press("left")
	press("backspace")
	typeValue("3")
	save("1230", 1230)
	press("tab")
	press("enter")
	if !strings.HasPrefix(a.picker.items[0].label, "Inherit (1230)") {
		t.Fatalf("missing inherited value: %v", a.picker.items)
	}
	typeValue("1")
	save("1", 1)
	if a.picker.title != "Saved · 1 line per page" {
		t.Fatalf("saved page size: %q", a.picker.title)
	}
	press("tab")
	press("enter")
	typeValue("42")
	save("42", 1)
	press("tab")
	press("enter")
	press("up")
	save("Inherit (42)", 42)
	press("tab")
	press("enter")
	press("home")
	save("Default (1000)", 1000)
	a.host.Config.Options.Overrides = []string{"tui.pager_lines=50"}
	press("enter")
	typeValue("30")
	save("30", 50)
	press("escape")
	a.host.Config = a.conv.CurrentConfig()
	press("ctrl-o")
	if a.view.pager == nil || a.view.pager.index.PageLines() != 50 {
		t.Fatal("next Ctrl+O did not use the effective value")
	}
}

func TestConfigPagerKeepsLiveSizeOnConflictOrInvalidProject(t *testing.T) {
	a := testApp(t)
	a.pagerLines = 25
	a.submit("/config")
	a.handle(tui.Key{Code: "end"})
	for _, edit := range []struct{ dir, value, want string }{
		{a.host.Config.Home, "12", "12"},
		{filepath.Join(a.space.Cwd, ".clara"), "0", "44"},
	} {
		a.handle(tui.Key{Code: "enter"})
		if err := os.MkdirAll(edit.dir, 0700); err != nil {
			t.Fatal(err)
		}
		body := `{"tui":{"pager_lines":` + edit.value + `}}`
		if err := os.WriteFile(filepath.Join(edit.dir, "settings.json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		a.handle(tui.Key{Code: "text", Text: "44"})
		a.handle(tui.Key{Code: "enter"})
		if a.op == nil {
			t.Fatal("expected save")
		}
		result := <-a.op
		a.stopOp()
		a.op = nil
		a.applyPicker(result)
		if result.err == nil || a.pagerPageSize() != 25 || a.picker == nil || a.picker.items[a.picker.selected].description != edit.want {
			t.Fatalf("unexpected save result for %s: %+v", edit.dir, result)
		}
	}
}

func TestConfigTitleKeepsColumnsWhenSwitchingScope(t *testing.T) {
	a := testApp(t)
	a.submit("/config")
	global := a.picker
	a.handle(tui.Key{Code: "tab"})
	project := a.picker
	threshold := tui.Width(global.configTitle(80))
	withoutBrackets := strings.NewReplacer("[", " ", "]", " ")
	for _, width := range []int{threshold - 1, threshold} {
		before, after := global.configTitle(width), project.configTitle(width)
		if withoutBrackets.Replace(before) != withoutBrackets.Replace(after) {
			t.Errorf("scope switch moved columns at width %d: %q -> %q", width, before, after)
		}
	}
}

func TestConfigPickerSwitchesScopeWithoutSavingPendingChoice(t *testing.T) {
	a := testApp(t)
	a.view.Width, a.view.Height = 30, 9
	a.submit("/config")
	for i, field := range a.picker.config.fields {
		if field.key == "runtime_mode" {
			a.picker.selected = i
			break
		}
	}
	index := a.picker.selected
	checkScope := func(active, hint string) {
		t.Helper()
		rows := a.pane().Rows
		for _, row := range rows {
			if tui.Width(row) > a.view.Width {
				t.Fatalf("row too wide: %q", row)
			}
		}
		if !strings.Contains(rows[0], active) || !strings.Contains(rows[len(rows)-1], hint) {
			t.Fatalf("missing scope indicator or shortcut: %v", rows)
		}
	}
	press := func(code string) { a.handle(tui.Key{Code: code}) }
	checkScope("[Global]", "Tab Project")
	press("enter")
	press("down")
	press("tab")
	checkScope("[Project]", "Tab Global")
	if p := a.picker; p.kind != "config-value" || p.previous.selected != index || p.selected != 0 {
		t.Fatalf("wrong item after switching tabs: %+v", p)
	}
	if _, err := os.Stat(filepath.Join(a.space.Cwd, ".clara", "settings.json")); !os.IsNotExist(err) {
		t.Fatal("switching tabs wrote a project preference")
	}
	press("backtab")
	checkScope("[Global]", "Tab Project")
	if a.picker.selected != 0 {
		t.Fatal("unconfirmed value leaked across tabs")
	}
	press("down")
	press("enter")
	p := awaitPicker(t, a)
	value, set, err := p.config.editor.Get("runtime_mode")
	if err != nil || !set || value != "" || p.items[index].description != "Standard" {
		t.Fatalf("explicit standard mode: %v, %v, %v", value, set, err)
	}
	press("tab")
	if a.picker.selected != index || a.picker.items[index].description != "Inherit (Standard)" {
		t.Fatal("switch lost the selected field")
	}
	press("enter")
	press("escape")
	if a.picker.kind != "config" || !a.picker.config.editor.Project {
		t.Fatal("Esc should return to the project list")
	}
	press("ctrl-c")
	if a.picker != nil {
		t.Fatal("Ctrl+C should close the picker")
	}
}

func TestConfigPickerSharedScopeAndReadError(t *testing.T) {
	a := testApp(t)
	home := a.host.Config.Home
	a.host.Config.Home = filepath.Join(a.space.Cwd, ".clara")
	a.submit("/config")
	original := a.picker
	a.handle(tui.Key{Code: "tab"})
	if original == nil || a.picker != original || strings.Contains(strings.Join(a.pane().Rows, " "), "Project") {
		t.Fatal("offered a second tab for the global directory")
	}
	a.handle(tui.Key{Code: "escape"})
	a.host.Config.Home = home
	a.submit("/config")
	original = a.picker
	project := filepath.Join(a.space.Cwd, ".clara")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "settings.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	a.handle(tui.Key{Code: "tab"})
	if a.picker != original || !strings.Contains(a.view.Buffer.String(), "expected a JSON object") {
		t.Fatal("failed tab switch should report the error and keep the previous picker")
	}
}

func TestConfigPickerKeepsConcurrentEdit(t *testing.T) {
	a := testApp(t)
	a.submit("/config invalid")
	if a.picker != nil || !strings.Contains(a.view.Buffer.String(), "usage: /config") {
		t.Fatal("unsupported scope should report usage")
	}
	a.submit("/config")
	a.handle(tui.Key{Code: "enter"})
	path := filepath.Join(a.host.Config.Home, "settings.json")
	if err := os.WriteFile(path, []byte(`{"tui":{"prompt_suggestions":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	a.handle(tui.Key{Code: "end"})
	a.handle(tui.Key{Code: "enter"})
	if a.op == nil {
		t.Fatal("expected a save operation")
	}
	result := <-a.op
	a.stopOp()
	if result.err == nil || result.picker == nil || result.picker.items[0].description != "On" {
		t.Fatalf("expected conflict and current settings: %+v", result)
	}
}
