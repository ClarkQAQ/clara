package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/hinshun/vt10x"
)

func TestWindowScreenPreservesColorsAndWideCursor(t *testing.T) {
	screen := vt10x.New(vt10x.WithSize(36, 3))
	_, _ = screen.Write([]byte("\x1b[31mred\x1b[0m \x1b[7mselected\x1b[0m\r\n\x1b[48;2;20;80;200m宽\x1b[0m"))
	painter := Screen{Width: 36, Color: true}
	view := painter.Terminal(screen, true)
	if !strings.Contains(view.Rows[0], "\x1b[38;5;1mred") || !strings.Contains(view.Rows[0], ReverseVideo+"selected") || !strings.Contains(view.Rows[1], "\x1b[48;2;20;80;200m宽") {
		t.Fatalf("terminal colors: %q", view.Rows)
	}
	if view.Cursor == nil || view.Cursor.Column != 2 || view.Cursor.Row != 1 {
		t.Fatalf("cursor: %+v", view.Cursor)
	}
	painter.Color = false
	plain := painter.Terminal(screen, false)
	if plain.Cursor != nil || plain.Rows[0] != ansi.Strip(view.Rows[0]) || plain.Rows[1] != "宽" {
		t.Fatalf("plain output: %+v", plain)
	}
}
