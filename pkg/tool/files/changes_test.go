package files

import (
	"strings"
	"testing"
)

func TestTaskChangeVersions(t *testing.T) {
	var edits Changes
	ctx := WithChanges(t.Context(), &edits)
	trackTaskEdit(ctx, taskEdit{to: "a", after: "created\n"})
	trackTaskEdit(ctx, taskEdit{from: "a", to: "b", before: "created\n", after: "updated\nend\n"})
	trackTaskEdit(ctx, taskEdit{from: "c", to: "c", before: "one\ntwo\n", after: "one\nthree\n"})
	trackTaskEdit(ctx, taskEdit{from: "c", to: "c", before: "other\n", after: "final\n"})
	trackTaskEdit(ctx, taskEdit{from: "d", to: "e", before: "d", after: "d"})
	trackTaskEdit(ctx, taskEdit{to: "removed", after: "x"})
	trackTaskEdit(ctx, taskEdit{from: "removed", before: "x"})
	changes := edits.Take()
	if len(changes) != 4 || changes[0].Path != "b" || changes[0].Kind != "created" || changes[0].Added != 2 ||
		changes[1].Diff != "@@ -2,1 +2,1 @@\n-two\n+three\n" || !strings.Contains(changes[2].Diff, "-other") ||
		changes[3].OldPath != "d" || changes[3].Kind != "renamed" || changes[3].Diff != "" || len(edits.Take()) != 0 {
		t.Fatalf("incorrect changes: %+v", changes)
	}
	trackTaskEdit(ctx, taskEdit{from: "e", before: "a\nb"})
	trackTaskEdit(ctx, taskEdit{to: "long", after: strings.Repeat("line\n", 30000)})
	got := edits.Take()
	if len(got) != 2 || got[0].Removed != 2 || got[0].Kind != "deleted" || !got[1].Truncated || got[1].Added != 30000 {
		t.Fatal("expected deletion and bounded diff with full counts")
	}
}
