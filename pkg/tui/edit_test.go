package tui

import (
	"slices"
	"testing"
)

func TestInputRowsAndHighlights(t *testing.T) {
	const text = "ab界cd"
	rows, cursor := InputRows(text, len(text), 2, 2)
	if cursor != (Cursor{Row: 1, Column: 0}) || !slices.Equal(rows, []Row{{"cd", 5, 7}, {"", 7, 7}}) {
		t.Fatalf("rows %+v cursor %+v", rows, cursor)
	}
	rows, cursor = InputRows(text, 2, 2, 3)
	if cursor != (Cursor{Row: 1, Column: 0}) {
		t.Fatalf("wrapped boundary %+v", cursor)
	}
	screen := Screen{Color: true}
	styled := screen.HighlightRows(rows, []Range{{Start: 1, End: 6}}, 2)
	expected := []string{"a" + Accent + "b" + Reset, Accent + "界" + Reset, Accent + "c" + Reset + "d"}
	if !slices.Equal(styled, expected) {
		t.Fatalf("styled rows %q", styled)
	}
}
