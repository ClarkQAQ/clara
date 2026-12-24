package terminal

import (
	"strings"
	"testing"

	"clara/pkg/appwire"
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
	a.submit("/ultra")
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
		!strings.Contains(row, "Agent reasoning effort changed from Ultra to Max") {
		t.Fatalf("missing divider: %q", row)
	}
}

func TestRuntimeCommands(t *testing.T) {
	a := testApp(t)
	for _, step := range []struct{ cmd, mode, label string }{
		{"/ultra", "ultra", "Ultra"}, {"/persistent", "persistent", "Persistent ∞"}, {"/persistent", "", ""}, {"/ultra", "ultra", "Ultra"}, {"/ultra", "", ""},
	} {
		a.submit(step.cmd)
		meta := a.conv.Store.Meta()
		if meta.RuntimeMode != step.mode || !strings.Contains(modelLabel(meta), step.label) {
			t.Fatalf("%s: mode %s, label %s", step.cmd, meta.RuntimeMode, modelLabel(meta))
		}
	}
}
