package terminal

import (
	"fmt"
	"slices"
	"strings"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
)

type transcriptPager struct {
	view    painter
	at      time.Time
	toggle  string
	blocks  []displayBlock
	index   *tui.Pager
	painted int
	replay  bool
}

func (a *app) toggleOutputs() {
	p := &a.view
	a.dirty = true
	if p.pager != nil {
		if err := a.closePager(); err != nil {
			p.writeErr = err
		}
		return
	}
	r := &transcriptPager{
		view: painter{
			Screen:          tui.Screen{Width: p.Width, Height: p.Height, Color: p.Color},
			outputsExpanded: true, home: p.home,
			markdown: p.markdown, animate: p.animate, skillNames: slices.Clone(p.skillNames),
		},
		at:     time.Now(),
		toggle: a.host.Config.TUI.Hint("composer", "toggle_steps"),
	}
	p.eachHistory(r.capture)
	r.capture(a.thoughts.Pending(r.at))
	r.capture(toolCells(slices.Clone(a.toolGroup)))
	r.capture(a.streamCells(true))
	r.index = tui.NewPager(len(r.blocks), a.pagerPageSize(), func(i int) []string {
		return r.blocks[i].rows(&r.view, r.at)
	})

	// Reuse the live frame's origin and the visible part of compact history.
	// Queue its restoration ahead of any commits arriving while we read.
	p.Erase()
	r.view.Output, r.view.CursorHidden = p.Output, p.CursorHidden
	r.view.Buffer.Write(p.Buffer.Bytes())
	p.Buffer.Reset()
	if n := len(p.visibleHistory); n > 0 {
		fmt.Fprintf(&r.view.Buffer, "\x1b[%dA", n)
		for _, line := range p.visibleHistory {
			p.Buffer.WriteString(line)
			p.Buffer.WriteString("\r\n")
		}
	}
	p.pager = r
}

func (r *transcriptPager) capture(cells []session.Cell) {
	for b := range r.view.blocks(cells) {
		// A running log can grow or disappear before the next resize.
		if t := b.cell.Tool; t != nil && (t.Active() || t.Background()) {
			frozen := session.DisplayToolActivity(r.view.home, *t, true)
			b.cell.Tool = &frozen
		}
		for i, t := range b.children {
			if t.Active() || t.Background() {
				b.children[i] = session.DisplayToolActivity(r.view.home, t, true)
			}
		}
		r.blocks = append(r.blocks, b)
	}
}

func (r *transcriptPager) footer() string {
	width := r.view.Width
	count := fmt.Sprintf("%d/%d", r.index.Page(), r.index.Pages())
	label := "Page " + count
	for _, keys := range []string{
		"←/→ Prev/Next   Home/End First/Last   Esc/" + r.toggle + " Back",
		"←/→ Prev/Next   Esc/" + r.toggle + " Back",
		"←/→   Esc Back", "←/→", "",
	} {
		if space := width - tui.Width(keys) - len(label); space >= 2 {
			return r.view.Style(tui.Dim, keys+strings.Repeat(" ", space)) + r.view.Style(tui.Bold, label)
		}
	}
	return tui.Truncate(count, width)
}

func (r *transcriptPager) draw(p *painter) error {
	if p.writeErr != nil {
		return p.writeErr
	}
	if r.view.Width != p.Width {
		r.view.Width = p.Width
		r.index.Reflow()
	} else if r.view.Height == p.Height && r.painted == r.index.Page() {
		return nil
	}
	r.view.Height = p.Height
	page := r.index.Rows()
	overflow := max(0, len(page)-p.ContentHeight())
	// Once a page has entered native scrollback, cursor movement alone cannot
	// replace it. Repaint the selected page and replay compact history on exit.
	if overflow > 0 || r.replay {
		r.replay = true
		r.view.clearScreen()
		r.view.SetCursorVisible(false)
		r.view.commit(page[:overflow]...)
		if r.view.writeErr != nil {
			return r.view.writeErr
		}
	}
	rows := make([]string, p.Height)
	copy(rows, page[overflow:])
	if p.Height > 1 {
		rows[p.Height-1] = r.footer()
	}
	r.painted = r.index.Page()
	return r.view.Paint(tui.Layout{Rows: rows})
}

func (a *app) handlePager(input tui.Key) {
	if input.Code == "escape" || input.Code == "ctrl-c" || a.host.Config.TUI.Dispatch("composer", input.Code) == "ctrl-o" {
		a.toggleOutputs()
		return
	}
	p := a.view.pager.index
	switch input.Code {
	case "left", "page-up":
		p.GoTo(p.Page() - 1)
	case "right", "page-down":
		p.GoTo(p.Page() + 1)
	case "home":
		p.GoTo(1)
	case "end":
		p.GoTo(p.Pages())
	}
}

func (a *app) closePager() error {
	p := &a.view
	r := p.pager
	if r == nil {
		return nil
	}
	p.pager = nil
	a.reflow = a.reflow || r.replay
	r.view.Erase()
	p.CursorHidden = r.view.CursorHidden
	_, err := r.view.Buffer.WriteTo(p.Output)
	return err
}
