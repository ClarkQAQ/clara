package hashline

import "testing"

func TestStoreKeepsTagsForCollidingVersions(t *testing.T) {
	const path = "/notes.txt"
	const original = "first\nsecond\n"
	const changed = "first \nsecond\n"
	if Tag(original) != Tag(changed) {
		t.Fatal("test requires two file versions with the same canonical tag")
	}

	store := NewStore()
	first := store.Record(path, original, []int{2})
	second := store.Record(path, changed, []int{1})
	if first.Tag == second.Tag {
		t.Fatalf("both versions use tag %q", first.Tag)
	}
	if snapshot, found, current := store.lookupCurrent(path, first.Tag); !found || current || snapshot.Text != original {
		t.Fatalf("original snapshot = %+v, found = %v, current = %v", snapshot, found, current)
	}
	if snapshot, found, current := store.lookupCurrent(path, second.Tag); !found || !current || snapshot.Text != changed {
		t.Fatalf("changed snapshot = %+v, found = %v, current = %v", snapshot, found, current)
	}

	if snapshot := store.Record(path, original, nil); snapshot.Tag != first.Tag {
		t.Fatalf("reobserved original tag = %q, want %q", snapshot.Tag, first.Tag)
	}
	if snapshot := store.Record(path, "\ufefffirst \r\nsecond\r\n", []int{2}); snapshot.Tag != second.Tag || !snapshot.Seen[1] || !snapshot.Seen[2] {
		t.Fatalf("reobserved changed snapshot = %+v, want tag %q and both lines visible", snapshot, second.Tag)
	}
	if snapshot, found, current := store.lookupCurrent(path, first.Tag); !found || current || snapshot.Seen[1] || !snapshot.Seen[2] {
		t.Fatalf("original visibility changed: %+v, found = %v, current = %v", snapshot, found, current)
	}
}
