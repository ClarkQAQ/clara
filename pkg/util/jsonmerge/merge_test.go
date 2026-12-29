package jsonmerge_test

import (
	"reflect"
	"slices"
	"testing"

	"clara/pkg/util/jsonmerge"
)

type object = map[string]any

func TestOverlayAndPatch(t *testing.T) {
	base := object{"nested": object{"a": 1, "b": 2}, "keep": 1}
	updates := object{"nested": object{"a": nil, "c": 3}}
	patched := jsonmerge.Patch(base, updates)
	if !reflect.DeepEqual(patched, object{"nested": object{"b": 2, "c": 3}, "keep": 1}) || base["nested"].(object)["a"] != 1 {
		t.Fatalf("patch = %v, base = %v", patched, base)
	}
	jsonmerge.Overlay(base, updates)
	if !reflect.DeepEqual(base, object{"nested": object{"a": nil, "b": 2, "c": 3}, "keep": 1}) {
		t.Fatalf("overlay = %v", base)
	}
}

func TestApplyPreservesConcurrentEdits(t *testing.T) {
	base := object{"x": object{"a": 1, "b": 2}, "y": object{"z": true}, "q": "text"}
	current := object{"x": object{"a": 3, "b": 2}, "q": "manual"}
	edits := object{"x": object{"a": 4, "b": 5}, "y": object{"z": false}, "q": "text", "new": object{}}
	changed, conflicts := jsonmerge.Apply(base, current, edits)
	want := object{"x": object{"a": 3, "b": 5}, "q": "manual", "new": object{}}
	if !changed || !slices.Equal(conflicts, []string{"x.a", "y"}) || !reflect.DeepEqual(current, want) {
		t.Fatalf("changed = %v, conflicts = %v, current = %v", changed, conflicts, current)
	}
	if changed, _ := jsonmerge.Apply(base, current, edits); changed {
		t.Fatal("same edits changed current twice")
	}
}
