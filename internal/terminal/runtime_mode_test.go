package terminal

import (
	"slices"
	"strings"
	"testing"

	session "clara/internal/store/code"
	"clara/pkg/appwire"
)

func TestModelDividersMatchSavedTranscript(t *testing.T) {
	a := testApp(t)
	a.submit("/ultra")
	a.applySelection(appwire.Selection{Model: "demo", Effort: "max"}, false)
	a.applySelection(appwire.Selection{Model: "demo", Effort: "max"}, false)
	boundary := transcriptBoundaries(a.conv.Store.Meta(), nil, nil, a.conv.Store.ModelChanges())
	saved := boundary(0)
	if len(saved) != 2 || !slices.EqualFunc(saved, a.view.history, func(x, y session.Cell) bool {
		return x.Kind == modelChangedKind && x.Kind == y.Kind && x.Text == y.Text
	}) {
		t.Fatalf("saved %+v, live %+v", saved, a.view.history)
	}
	if row := a.view.cellRows(saved[1])[0]; !strings.HasPrefix(row, "──") || !strings.HasSuffix(row, "──") ||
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
