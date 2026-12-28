package terminal

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/hinshun/vt10x"
)

func TestWindowScreenPreservesColorsAndWideCursor(t *testing.T) {
	screen := vt10x.New(vt10x.WithSize(36, 3))
	_, _ = screen.Write([]byte("\x1b[31mred\x1b[0m \x1b[7mselected\x1b[0m\r\n\x1b[48;2;20;80;200m宽\x1b[0m"))
	painter := painter{width: 36, color: true}
	view := painter.terminalScreen(screen, true)
	if !strings.Contains(view.rows[0], "\x1b[38;5;1mred") || !strings.Contains(view.rows[0], reverseVideo+"selected") || !strings.Contains(view.rows[1], "\x1b[48;2;20;80;200m宽") {
		t.Fatalf("terminal colors: %q", view.rows)
	}
	if view.cursor == nil || view.cursor.column != 2 || view.cursor.row != 1 {
		t.Fatalf("cursor: %+v", view.cursor)
	}
	painter.color = false
	plain := painter.terminalScreen(screen, false)
	if plain.cursor != nil || plain.rows[0] != ansi.Strip(view.rows[0]) || plain.rows[1] != "宽" {
		t.Fatalf("plain output: %+v", plain)
	}
}
