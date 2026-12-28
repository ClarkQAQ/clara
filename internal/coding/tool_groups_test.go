package coding

import (
	"slices"
	"strings"
	"testing"

	session "clara/internal/store/code"
	"clara/pkg/appwire"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestCodeToolGroupInheritance(t *testing.T) {
	var requests []model.Call
	c, host := testHost(t, t.TempDir(), fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		requests = append(requests, call)
		return demoText("Done"), nil
	}})
	check := func(scope string, enabled *bool, want bool) {
		t.Helper()
		var change *appwire.ToolGroupChange
		if scope != "" {
			change = &appwire.ToolGroupChange{Scope: scope, Name: "terminal", Enabled: enabled}
		}
		view, err := c.ToolGroups(t.Context(), change)
		if err != nil || view.Effective["terminal"] != want {
			t.Fatal(view, err)
		}
		finish(t, c, prompt.Execute, "inspect")
		call := requests[len(requests)-1]
		terminal := slices.ContainsFunc(call.ScriptTools, func(t model.Tool) bool { return t.GetName() == "clara__terminal__open" })
		if terminal != want || strings.Contains(contextText(call.Prompt), "clara__terminal") != want {
			t.Fatalf("got terminal=%t want=%t, settings=%+v", terminal, want, view)
		}
	}
	check("", nil, true)
	check("session", new(true), true)
	check("global", new(false), true)
	workspace, id := c.Workspace, c.Store.Meta().ID
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := session.Open(host.Config.Home, id, workspace.Root)
	if err != nil {
		t.Fatal(err)
	}
	c, err = host.Open(t.Context(), workspace, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	check("", nil, true)
	check("session", nil, false)
	check("global", new(true), true)
	check("session", new(false), false)
	if _, err = c.ToolGroups(t.Context(), &appwire.ToolGroupChange{Name: "codemode", Scope: "session", Enabled: new(false)}); err != nil {
		t.Fatal(err)
	}
	finish(t, c, prompt.Execute, "direct only")
	call := requests[len(requests)-1]
	if len(call.ScriptTools) > 0 || strings.Contains(contextText(call.Prompt), "<codemode>") {
		t.Fatal("stale script catalog")
	}
	for _, item := range call.Tools {
		switch item.GetName() {
		case "bash", "read", "write", "edit", "handoff":
		default:
			t.Fatalf("script tool escaped: %s", item.GetName())
		}
	}
}
