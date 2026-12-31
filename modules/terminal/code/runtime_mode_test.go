package terminal

import (
	"strings"
	"testing"

	"clara/internal/selected/settings/code"
	"clara/pkg/appwire"
	"clara/pkg/model"
	"clara/pkg/tui"
)

func TestModelDividersMatchSavedTranscript(t *testing.T) {
	a := testApp(t)
	send := func(text string) {
		t.Helper()
		a.submit(text)
		for a.run != nil {
			a.onRunEvent(<-a.events)
		}
	}
	a.submit("/model swarm")
	send("first")
	start := len(a.view.history)
	a.applySelection(appwire.Selection{Model: "demo", Effort: "low"}, false)
	a.applySelection(appwire.Selection{Model: "demo", Effort: "max"}, false)
	if len(a.view.history) != start || len(a.conv.Store.ModelChanges()) != 0 {
		t.Fatalf("selection created a divider before send: %+v", a.view.history[start:])
	}
	send("second")
	boundary := transcriptBoundaries(a.conv.Store.Meta(), nil, nil, a.conv.Store.ModelChanges())
	saved := boundary(1)
	live := a.view.history[start:]
	if len(saved) != 1 || len(live) < 2 || live[0].Kind != modelChangedKind || live[0].Text != saved[0].Text || live[1].Kind != "user" {
		t.Fatalf("saved %+v, live %+v", saved, live)
	}
	if row := a.view.cellRows(saved[0])[0]; !strings.HasPrefix(row, "──") || !strings.HasSuffix(row, "──") ||
		!strings.Contains(row, "Agent reasoning effort changed from Swarm to Max") {
		t.Fatalf("missing divider: %q", row)
	}
}

func TestRuntimeCommands(t *testing.T) {
	a := testApp(t)
	for _, step := range []struct{ cmd, mode, label string }{
		{"/model swarm", "swarm", "Swarm"}, {"/model persistent", "persistent", "Persistent"}, {"/model persistent", "", ""}, {"/model swarm", "swarm", "Swarm"}, {"/model swarm", "", ""},
	} {
		a.submit(step.cmd)
		meta := a.conv.Store.Meta()
		if meta.RuntimeMode != step.mode || !strings.Contains(modelLabel(meta), step.label) {
			t.Fatalf("%s: mode %s, label %s", step.cmd, meta.RuntimeMode, modelLabel(meta))
		}
	}
}

func TestModelCommandSelectsSwarmAndRestoresProviderEffort(t *testing.T) {
	a := testApp(t)
	a.host.Config.Models["demo"] = setting.Model{ID: "demo", SupportedReasoningLevels: []model.ReasoningEffort{"high", "low"}}
	if err := a.conv.Store.SetSelection("", "demo", "low", "low"); err != nil {
		t.Fatal(err)
	}
	a.submit("/model set demo swarm")
	a.handle(tui.Key{Code: "enter"})
	if !strings.Contains(a.status(), "demo Swarm") {
		t.Fatal(a.status())
	}
	a.showStatus()
	if text := a.view.history[len(a.view.history)-1].Text; !strings.Contains(text, "Agent effort  high") || !strings.Contains(text, "Plan effort  high") {
		t.Fatal(text)
	}
	a.submit("/model swarm")
	if !strings.Contains(a.status(), "demo low") {
		t.Fatal(a.status())
	}
	a.submit("/model persistent")
	a.submit("/model set demo low")
	a.handle(tui.Key{Code: "enter"})
	if meta := a.conv.Store.Meta(); meta.RuntimeMode != "" || meta.Effort != "low" || meta.PlanEffort != "low" {
		t.Fatalf("ordinary effort did not replace Persistent: %+v", meta)
	}
}
