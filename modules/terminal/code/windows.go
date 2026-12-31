package terminal

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"clara/pkg/tui"
	"github.com/hinshun/vt10x"
)

type windowAction struct {
	Op     string `json:"op"`
	Window string `json:"window,omitempty"`
	Name   string `json:"name,omitempty"`
	Text   string `json:"text,omitempty"`
	Offset int64  `json:"offset"`
	Cols   int    `json:"cols,omitempty"`
	Rows   int    `json:"rows,omitempty"`
	Wait   string `json:"wait"`
}

type windowInfo struct {
	Window                                          int
	Terminal, Name, Cwd, Opener, Status, Foreground string
	Running, Unread                                 bool
	ExitCode                                        *int
	Cols, Rows                                      int
}

func (w windowInfo) title() string {
	title := fmt.Sprintf("Terminal %d", w.Window)
	if name := tui.SingleLine(w.Name); name != "" {
		title = fmt.Sprintf("#%d %s", w.Window, name)
	}
	title += " · " + w.Status
	if w.ExitCode != nil {
		title += fmt.Sprintf(" (%d)", *w.ExitCode)
	}
	if w.Foreground != "" {
		title += " · " + tui.SingleLine(w.Foreground)
	}
	return title
}

type windowUpdate struct {
	windowInfo
	Windows    []windowInfo
	Output     string
	NextOffset int64
	op         string
	err        error
}

type terminalPane struct {
	windowInfo
	screen    vt10x.Terminal
	offset    int64
	input     strings.Builder
	lastRead  time.Time
	detaching bool
}

func (a *app) terminalCommand(op, arg string) {
	if a.windowUpdates != nil {
		a.hint = "Waiting for terminal"
		return
	}
	action := windowAction{Op: op, Window: arg}
	switch op {
	case "open":
		action.Cols, action.Rows = a.windowSize()
	case "close-all":
		action.Op = "stop"
	case "rename":
		action.Window, action.Name = splitCommand(arg)
	case "attach":
		action.Op = "read"
	}
	a.requestWindow(action)
}

func (a *app) windowSize() (int, int) {
	return max(a.view.Width, 1), max(a.view.ContentHeight()-1, 1)
}

func (a *app) requestWindow(action windowAction) {
	if a.conv == nil || a.conv.TerminalManager == nil {
		a.notice(errors.New("terminal unavailable"))
		return
	}
	action.Wait = "none"
	manager := a.conv.TerminalManager
	updates := make(chan windowUpdate, 1)
	a.windowUpdates = updates
	go func() {
		update := windowUpdate{op: action.Op}
		if action.Op == "stop" {
			update.err = stopWindows(a.ctx, manager)
			updates <- update
			return
		}
		data, err := json.Marshal(action)
		if err == nil {
			data, err = manager.Action(a.ctx, "view/tui", false, data)
		}
		if err == nil {
			err = json.Unmarshal(data, &update)
		}
		update.err = err
		updates <- update
	}()
}

func (a *app) acceptWindow(update windowUpdate) {
	if update.err != nil {
		a.detachWindow()
		a.notice(update.err)
		a.dirty = true
		return
	}
	switch update.op {
	case "list":
		lines := make([]string, 0, len(update.Windows))
		for _, w := range update.Windows {
			title := w.title() + " · " + w.Opener + " · " + tui.SingleLine(w.Cwd)
			if w.Unread {
				title += " · unread"
			}
			lines = append(lines, title)
		}
		a.report("Terminal windows · /terminal attach WINDOW", "No terminal windows · /terminal open", lines)
	case "stop":
		a.view.message("notice", "Terminal windows stopped")
	case "close":
		a.view.message("notice", fmt.Sprintf("Closed terminal #%d", update.Window))
	case "rename":
		a.view.message("notice", "Renamed · "+update.title())
	case "capture":
		a.view.message("notice", update.title()+"\n"+tui.Clean(update.Output))
	default:
		attaching := a.window == nil
		if attaching {
			_, restore := tui.KeyboardMode()
			a.view.Buffer.WriteString(restore + "\x1b[?2004l")
			a.window = &terminalPane{screen: vt10x.New(vt10x.WithSize(max(1, update.Cols), max(1, update.Rows)))}
			a.windowRaw.Store(true)
		}
		pane := a.window
		if pane.terminalSizeChanged(update) {
			pane.screen.Resize(update.Cols, update.Rows)
		}
		if update.op == "read" && update.Output == "" && pane.windowInfo == update.windowInfo && !pane.detaching {
			return
		}
		pane.windowInfo = update.windowInfo
		if update.op != "resize" {
			pane.offset = update.NextOffset
			if update.Output != "" {
				_, _ = pane.screen.Write([]byte(update.Output))
			}
		}
		if attaching && update.op == "read" && pane.Running {
			cols, rows := a.windowSize()
			a.requestWindow(windowAction{Op: "send", Window: pane.Terminal, Offset: pane.offset, Cols: cols, Rows: rows})
		}
		if pane.detaching && (pane.input.Len() == 0 || !pane.Running) {
			a.detachWindow()
		}
	}
	a.dirty = true
}

func (p *terminalPane) terminalSizeChanged(update windowUpdate) bool {
	cols, rows := p.screen.Size()
	return update.Cols > 0 && update.Rows > 0 && (cols != update.Cols || rows != update.Rows)
}

// Keep at most one request in flight. A send returns the same output range as a
// read, so polling and user input can share one byte cursor without racing.
func (a *app) pollWindow(now time.Time) {
	pane := a.window
	if pane == nil || !pane.Running || a.windowUpdates != nil {
		return
	}
	cols, rows := a.windowSize()
	action := windowAction{Op: "read", Window: pane.Terminal, Offset: pane.offset}
	switch {
	case pane.input.Len() > 0:
		action.Op, action.Text = "send", pane.input.String()
		action.Cols, action.Rows = cols, rows
		pane.input.Reset()
	case cols != pane.Cols || rows != pane.Rows:
		action.Op, action.Cols, action.Rows = "resize", cols, rows
	case now.Sub(pane.lastRead) < 80*time.Millisecond:
		return
	}
	pane.lastRead = now
	a.requestWindow(action)
}

func (a *app) windowKey(input tui.Key) {
	pane := a.window
	switch input.Code {
	case "detach":
		if pane.input.Len() > 0 && pane.Running {
			pane.detaching = true
			a.pollWindow(time.Now())
		} else {
			a.detachWindow()
		}
	case "terminal":
		if pane.Running {
			if err := a.resize(); err != nil {
				a.detachWindow()
				a.notice(err)
				return
			}
			pane.input.WriteString(input.Text)
			a.pollWindow(time.Now())
		} else {
			a.detachWindow()
		}
	}
}

func (a *app) detachWindow() {
	if a.window == nil {
		return
	}
	a.windowRaw.Store(false)
	a.window = nil
	a.windowUpdates = nil
	enable, _ := tui.KeyboardMode()
	a.view.Buffer.WriteString(enable + "\x1b[?2004h")
	a.dirty = true
}

func (a *app) windowLayout() tui.Layout {
	pane := a.window
	title := fmt.Sprintf("%s · %d×%d · Ctrl+] detach", pane.title(), pane.Cols, pane.Rows)
	if !pane.Running {
		title = pane.title() + " · Press any key to return"
	}
	out := a.view.Terminal(pane.screen, pane.Running)
	if a.view.ContentHeight() > 1 {
		out = out.Prepend([]string{a.view.Style(tui.Accent, tui.Truncate(title, a.view.Width))})
	}
	return out
}
