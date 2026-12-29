package tui

import (
	"slices"
	"testing"
)

func TestWrapAndMotionUseGraphemes(t *testing.T) {
	const text = "界e\u0301\nq"
	rows := Wrap(text, 2)
	expected := []Row{{"界", 0, 3}, {"e\u0301", 3, 6}, {"q", 7, 8}}
	if !slices.Equal(rows, expected) {
		t.Fatalf("wrapped = %+v", rows)
	}
	if Width(text[:6]) != 3 || Truncate(text, 3) != "界…" {
		t.Fatalf("width or truncation mismatch")
	}
	if GraphemeBoundary(text, 4, -1) != 3 || GraphemeBoundary(text, 4, 1) != 6 || MoveGrapheme(text, 6, -1) != 3 || MoveGrapheme(text, 3, 1) != 6 {
		t.Fatal("cursor split a combining sequence")
	}
	if MoveWord(text, 0, 1) != 7 || MoveWord(text, 7, -1) != 0 {
		t.Fatal("cursor missed word boundary")
	}
}

func TestVerticalMotionRestoresColumn(t *testing.T) {
	const text = "界ab\nx\n12345"
	var motion VerticalMotion
	at := motion.Move(text, len("界a"), 1, 12)
	if at != len("界ab\nx") {
		t.Fatalf("short line at %d", at)
	}
	if got := motion.Move(text, at, 1, 12); got != len("界ab\nx\n123") {
		t.Fatalf("long line at %d", got)
	}
	motion.Reset()
	if got := motion.Move(text, at, 1, 12); got != len("界ab\nx\n1") {
		t.Fatalf("after reset at %d", got)
	}
}
