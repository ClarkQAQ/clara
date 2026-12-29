// Package tui renders terminal content in the primary screen and scrollback.
package tui

import (
	"bytes"
	"fmt"
	"io"
	"slices"
)

// Screen draws a replaceable frame after the text in Buffer. Set Output,
// Width and Height before painting. A Screen belongs to a single UI loop.
type Screen struct {
	Output       io.Writer
	Buffer       bytes.Buffer
	Width        int
	Height       int
	frameRows    int
	cursorRow    int
	CursorHidden bool
	lastFrame    paintedFrame
	Color        bool
}

type paintedFrame struct {
	rows          []string
	cursor        Cursor
	width, height int
}

func (p *Screen) FrameRows() int { return p.frameRows }
func (p *Screen) CursorRow() int { return p.cursorRow }

// Clear discards pending writes and queues a full screen and scrollback reset.
func (p *Screen) Clear() {
	p.Buffer.Reset()
	p.Buffer.WriteString("\x1b[0m\x1b[r\x1b[H\x1b[2J\x1b[3J")
	p.frameRows = 0
	p.cursorRow = 0
	p.lastFrame = paintedFrame{}
}

const (
	Reset        = "\x1b[0m"
	Dim          = "\x1b[2m"
	Bold         = "\x1b[1m"
	Accent       = "\x1b[36m"
	Purple       = "\x1b[95m"
	Red          = "\x1b[31m"
	ReverseVideo = "\x1b[7m"
)

func (p *Screen) Style(code, text string) string {
	if !p.Color || code == "" || text == "" {
		return text
	}
	return code + text + Reset
}

func (p *Screen) Erase() {
	p.lastFrame = paintedFrame{}
	if p.frameRows == 0 {
		return
	}
	p.Buffer.WriteByte('\r')
	if p.cursorRow > 0 {
		fmt.Fprintf(&p.Buffer, "\x1b[%dA", min(p.cursorRow, max(p.Height-1, 0)))
	}
	// Erasing from the top-left sends the whole live frame to tmux scrollback.
	p.Buffer.WriteString("\x1b[K")
	if p.frameRows > 1 && p.Height > 1 {
		p.Buffer.WriteString("\x1b[B\x1b[J\x1b[A")
	}
	p.frameRows = 0
	p.cursorRow = 0
}

func (p *Screen) SetCursorVisible(visible bool) {
	if visible == !p.CursorHidden {
		return
	}
	if visible {
		p.Buffer.WriteString("\x1b[?25h")
	} else {
		p.Buffer.WriteString("\x1b[?25l")
	}
	p.CursorHidden = !visible
}

func (p *Screen) ContentHeight() int {
	return max(1, p.Height-1)
}

// Fit clips a live layout, preserving its cursor row and one blank bottom row.
func (p *Screen) Fit(view Layout) Layout {
	view = view.Slice(0, p.ContentHeight())
	if p.Height > 1 {
		minRows := 0
		if view.Cursor != nil {
			minRows = view.Cursor.Row + 1
		}
		for len(view.Rows) > minRows && view.Rows[len(view.Rows)-1] == "" {
			view.Rows = view.Rows[:len(view.Rows)-1]
		}
		view.Rows = append(view.Rows, "")
	}
	return view
}

// Paint replaces the live frame and flushes buffered writes to Output.
func (p *Screen) Paint(view Layout) error {
	visible := view.Cursor != nil && view.Cursor.Column >= 0 && view.Cursor.Column < p.Width
	cursor := Cursor{Column: -1}
	if visible {
		cursor = *view.Cursor
	}
	last := p.lastFrame
	if p.Buffer.Len() == 0 && p.Width == last.width && p.Height == last.height && cursor == last.cursor && slices.Equal(view.Rows, last.rows) {
		return nil
	}
	p.Erase()
	for index, line := range view.Rows {
		if index > 0 {
			p.Buffer.WriteString("\r\n")
		}
		p.Buffer.WriteString(line)
		p.Buffer.WriteString("\x1b[K")
	}
	p.frameRows = len(view.Rows)
	p.cursorRow = max(0, p.frameRows-1)
	if visible {
		p.Buffer.WriteByte('\r')
		if up := p.cursorRow - cursor.Row; up > 0 {
			fmt.Fprintf(&p.Buffer, "\x1b[%dA", up)
		}
		fmt.Fprintf(&p.Buffer, "\x1b[%dG", cursor.Column+1)
		p.cursorRow = cursor.Row
	}
	p.SetCursorVisible(visible)
	if _, err := p.Buffer.WriteTo(p.Output); err != nil {
		return err
	}
	p.lastFrame = paintedFrame{rows: slices.Clone(view.Rows), cursor: cursor, width: p.Width, height: p.Height}
	return nil
}

func (p *Screen) Finish(restoreKeys string) error {
	p.Erase()
	p.Buffer.WriteString(restoreKeys)
	p.Buffer.WriteString("\x1b[0m\x1b[?2004l\x1b[?25h")
	p.CursorHidden = false
	_, err := p.Buffer.WriteTo(p.Output)
	return err
}
