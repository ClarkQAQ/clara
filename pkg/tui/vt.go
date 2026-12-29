package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/hinshun/vt10x"
)

// Terminal renders a VT screen with ANSI colors and a display-column cursor.
func (p *Screen) Terminal(screen vt10x.Terminal, running bool) Layout {
	screen.Lock()
	defer screen.Unlock()
	cols, rows := screen.Size()
	cursor := screen.Cursor()
	out := Layout{Rows: make([]string, rows)}
	for y := range rows {
		var line strings.Builder
		fg, bg := vt10x.DefaultFG, vt10x.DefaultBG
		for x := range cols {
			if running && screen.CursorVisible() && x == cursor.X && y == cursor.Y {
				out.Cursor = &Cursor{Row: y, Column: ansi.StringWidth(line.String())}
			}
			cell := screen.Cell(x, y)
			if p.Color && (fg != cell.FG || bg != cell.BG) {
				if fg != vt10x.DefaultFG || bg != vt10x.DefaultBG {
					line.WriteString(Reset)
				}
				fg, bg = cell.FG, cell.BG
				writeCellColors(&line, fg, bg)
			}
			line.WriteRune(cell.Char)
		}
		if fg != vt10x.DefaultFG || bg != vt10x.DefaultBG {
			line.WriteString(Reset)
		}
		out.Rows[y] = ansi.Truncate(strings.TrimRight(line.String(), " "), p.Width, "")
	}
	return out
}

func writeCellColors(line *strings.Builder, fg, bg vt10x.Color) {
	if fg == vt10x.DefaultBG || bg == vt10x.DefaultFG {
		line.WriteString(ReverseVideo)
		fg, bg = bg, fg
	}
	for i, color := range [...]vt10x.Color{fg, bg} {
		code := 38 + i*10
		switch {
		case color < 256:
			fmt.Fprintf(line, "\x1b[%d;5;%dm", code, color)
		case color < vt10x.DefaultFG:
			fmt.Fprintf(line, "\x1b[%d;2;%d;%d;%dm", code, color>>16, color>>8&255, color&255)
		}
	}
}
