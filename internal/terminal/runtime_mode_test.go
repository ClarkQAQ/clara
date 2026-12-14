package terminal

import (
	"strings"
	"testing"
)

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
