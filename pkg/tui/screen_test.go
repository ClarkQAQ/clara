package tui

import (
	"bytes"
	"strings"
	"testing"
)

func TestScreenPrimaryBuffer(t *testing.T) {
	var out bytes.Buffer
	s := Screen{Output: &out, Width: 20, Height: 4}
	view := s.Fit(Layout{Rows: []string{"text", "", "", "overflow"}, Cursor: &Cursor{Column: 2}})
	if err := s.Paint(view); err != nil {
		t.Fatal(err)
	}
	if s.FrameRows() != 2 || s.CursorRow() != 0 || strings.Contains(out.String(), "overflow") {
		t.Fatalf("live frame = %q", out.String())
	}
	n := out.Len()
	if err := s.Paint(view); err != nil || n != out.Len() {
		t.Fatalf("repaint: %q, %v", out.String(), err)
	}
	s.Clear()
	if err := s.Paint(Layout{Rows: []string{"snapshot"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(""); err != nil {
		t.Fatal(err)
	}
	for _, seq := range []string{"\x1b[3J", "snapshot", "\x1b[?25l", "\x1b[?25h"} {
		if !strings.Contains(out.String(), seq) {
			t.Errorf("missing %q in %q", seq, out.String())
		}
	}
	if strings.Contains(out.String(), "\x1b[?1049") {
		t.Fatal("alternate screen used")
	}
}
