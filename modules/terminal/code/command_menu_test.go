package terminal

import (
	"slices"
	"strings"
	"testing"

	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/tui"
)

func TestCommandMenuLevels(t *testing.T) {
	a := testApp(t)
	names := func() []string {
		var list []string
		for _, spec := range a.menuMatches() {
			list = append(list, spec.name)
		}
		return list
	}
	a.editor.replace("/")
	root := names()
	for _, spec := range commands {
		if strings.Contains(spec.name, " ") && slices.Contains(root, spec.name) {
			t.Fatalf("nested command at root: %s", spec.name)
		}
	}
	want := []string{
		"/model", "/status", "/config", "/provider", "/new", "/resume", "/fork", "/search", "/clear",
		"/plan", "/run", "/queue", "/context", "/compact", "/fold", "/pwd",
		"/terminal", "/cloud", "/skills", "/mcp", "/attach", "/help", "/exit",
	}
	if !slices.Equal(root, want) {
		t.Fatalf("root commands: %v", root)
	}
	a.editor.replace("/plan")
	a.handle(tui.Key{Code: "enter"})
	if a.mode != prompt.Plan {
		t.Fatal("enter on /plan should still start Plan mode")
	}
	a.editor.replace("/pl")
	a.handle(tui.Key{Code: "tab"})
	want = []string{"/plan checklist", "/plan propose", "/plan pause", "/plan continue", "/plan discard", "/plan off"}
	if a.editor.text != "/plan " || !slices.Equal(names(), want) {
		t.Fatalf("plan menu %q: %v", a.editor.text, names())
	}
	a.handle(tui.Key{Code: "up"})
	a.handle(tui.Key{Code: "enter"})
	if a.mode != prompt.Execute || a.editor.text != "" {
		t.Fatal("selected /plan off did not leave Plan mode")
	}
	a.editor.replace("/plan  d")
	a.handle(tui.Key{Code: "tab"})
	if a.editor.text != "/plan discard" || len(names()) != 0 {
		t.Fatalf("completion did not leave the command for confirmation: %q", a.editor.text)
	}
	a.editor.replace("/term")
	a.handle(tui.Key{Code: "tab"})
	want = []string{"/terminal list", "/terminal open", "/terminal attach", "/terminal rename", "/terminal capture", "/terminal restart", "/terminal close", "/terminal close-all"}
	if a.editor.text != "/terminal " || !slices.Equal(names(), want) {
		t.Fatalf("terminal menu %q: %v", a.editor.text, names())
	}
	a.editor.replace("/terminal ren")
	a.handle(tui.Key{Code: "tab"})
	if a.editor.text != "/terminal rename " {
		t.Fatalf("missing space for arguments: %q", a.editor.text)
	}
	for _, draft := range []string{"/terminal rename 2 build shell", "/terminal 4", "/review /plan", "/plan\ndiscard"} {
		a.editor.replace(draft)
		if got := names(); len(got) != 0 {
			t.Errorf("completion intercepted %q: %v", draft, got)
		}
	}
}

func TestCommandMenuPlanBusyAndPersistent(t *testing.T) {
	a := testApp(t)
	a.run = &core.Run{}
	a.editor.replace("/plan con")
	a.handle(tui.Key{Code: "enter"})
	if !strings.Contains(a.hint, "/plan continue") || a.editor.text != "/plan con" {
		t.Fatalf("blocked completion lost its draft or hint: %q %q", a.editor.text, a.hint)
	}
	a.editor.replace("/plan checklist")
	a.handle(tui.Key{Code: "enter"})
	if a.hint != noChecklistHint || a.editor.text != "" {
		t.Fatalf("checklist was blocked: %q %q", a.editor.text, a.hint)
	}
	a.run = nil
	a.submit("/model persistent")
	a.submit("/plan continue")
	if a.run != nil || !strings.Contains(a.view.Buffer.String(), "no approved plan to continue") {
		t.Fatal("/plan continue must not start unrelated Persistent work")
	}
}

func TestOldCommandsAreNotDispatched(t *testing.T) {
	a := testApp(t)
	a.submit("/help")
	help := a.view.history[len(a.view.history)-1].Text
	for _, spec := range commands {
		if !strings.Contains(help, spec.menuLabel()+" ") {
			t.Errorf("missing %q in help", spec.name)
		}
	}
	for _, old := range []string{
		"/diff", "/review", "/agent", "/checklist", "/propose-plan", "/discard-plan", "/pause", "/continue",
		"/session", "/session new", "/session resume", "/session fork", "/session clear", "/session status", "/session search",
		"/tools", "/tools skills", "/tools mcp", "/workspace", "/workspace diff", "/workspace pwd", "/workspace review",
		"/cancel", "/steps", "/output", "/answer", "/follow", "/withdraw", "/edit-queued",
		"/model demo low", "/swarm", "/persistent", "/login", "/logout", "/ps", "/stop",
		"/terminal 1", "/terminal build", "/quit",
	} {
		a.editor.replace(old)
		if matches := a.menuMatches(); len(matches) != 0 {
			t.Fatalf("obsolete command %q matched %v", old, matches)
		}
		if a.handle(tui.Key{Code: "enter"}) || a.editor.text != old || a.run != nil || a.op != nil || a.picker != nil || a.windowUpdates != nil {
			t.Fatalf("obsolete command %q exited, ran or lost the draft", old)
		}
		if last := a.view.history[len(a.view.history)-1]; !strings.Contains(last.Text, "unknown command") {
			t.Fatalf("%q: unexpected result %q", old, last.Text)
		}
	}
}

func TestContextIsStandalone(t *testing.T) {
	a := testApp(t)
	a.editor.replace("/cont")
	a.handle(tui.Key{Code: "tab"})
	if a.editor.text != "/context" || len(a.menuMatches()) != 0 {
		t.Fatalf("unexpected context completion %q", a.editor.text)
	}
	for _, old := range []string{"/context compact", "/context fold"} {
		a.editor.replace(old)
		a.handle(tui.Key{Code: "enter"})
		if a.editor.text != old || a.op != nil || len(a.inputHistory) != 0 {
			t.Fatalf("unexpected dispatch of %s", old)
		}
	}
}

func TestCommandPathsPreserveArguments(t *testing.T) {
	for _, test := range []struct{ input, path, args string }{
		{"/Search\tA  b", "/search", "A  b"},
		{"/MoDel  Set --provider A B/C high", "/model set", "--provider A B/C high"},
		{"/terminal rename 1 Build Logs", "/terminal rename", "1 Build Logs"},
		{"/queue follow first line\n  /plan discard", "/queue follow", "first line\n  /plan discard"},
		{"/plan continue", "/plan continue", ""},
	} {
		spec, args, found := parseCommand(test.input)
		if !found || spec.name != test.path || args != test.args {
			t.Errorf("%q => %q, %q, found=%t", test.input, spec.name, args, found)
		}
	}
}

func TestCommandGroupsAndRequiredArguments(t *testing.T) {
	a := testApp(t)
	for _, spec := range commands {
		if spec.kind != submenu && spec.kind != requiredArgs {
			continue
		}
		a.editor.replace(spec.name)
		a.handle(tui.Key{Code: "enter"})
		if a.editor.text != spec.name+" " || a.run != nil || a.op != nil || len(a.inputHistory) != 0 {
			t.Fatalf("unexpected dispatch of %s: %q", spec.name, a.editor.text)
		}
		matches := a.menuMatches()
		if (len(matches) > 0) != (spec.kind == submenu) {
			t.Fatalf("%q: wrong menu %v", spec.name, matches)
		}
	}
	a.editor.replace("/run")
	a.handle(tui.Key{Code: "enter"})
	a.handle(tui.Key{Code: "escape"})
	if len(a.menuMatches()) != 0 || a.editor.text != "/run " {
		t.Fatal("dismissal did not preserve the submenu draft")
	}
}
