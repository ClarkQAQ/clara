// Package loginui shares the Cloud sign-in form between the CLI and TUI.
package loginui

import (
	"context"
	"errors"
	"io"
	"os"

	"clara/internal/selected/devices/code"
	"clara/pkg/tui"
	"golang.org/x/term"
)

type Form struct {
	Instance, Method string
	at               int
	validation       string
}

func New(instance, method string) *Form {
	return &Form{Instance: instance, Method: method, at: len(instance)}
}

const Help = "↑/↓ Method · Enter Continue · Esc Cancel"

func (f *Form) Layout(p *tui.Screen, help string) tui.Layout {
	width := max(1, p.Width)
	label := func(s, style string) string { return p.Style(style, tui.Truncate(s, width)) }
	rows, cursor := tui.InputRows(f.Instance, f.at, width, max(1, p.ContentHeight()-5))
	view := tui.Layout{Rows: p.HighlightRows(rows, nil, width), Cursor: &cursor}
	if f.Instance == "" {
		view.Rows = []string{label("https://cloud.example.com", tui.Dim)}
	}
	view = view.Prepend([]string{label("Sign in to Clara Cloud", tui.Bold), label("Cloud URL", tui.Dim)})
	for _, option := range []struct{ method, title string }{{deviceagent.DeviceCode, "Device code"}, {deviceagent.Browser, "Browser"}} {
		prefix, style := "  ", ""
		if option.method == f.Method {
			prefix, style = "❯ ", tui.Accent
		}
		view.Rows = append(view.Rows, label(prefix+option.title, style))
	}
	if f.validation != "" {
		view.Rows = append(view.Rows, label(f.validation, tui.Red))
	} else if help != "" {
		view.Rows = append(view.Rows, label(help, tui.Dim))
	}
	return view
}

func (f *Form) Key(k tui.Key) (bool, error) {
	f.validation = ""
	value := f.Instance
	switch k.Code {
	case "ctrl-c", "escape":
		return false, context.Canceled
	case "enter":
		instance, err := deviceagent.NormalizeInstance(value)
		if err != nil {
			f.validation = err.Error()
			return false, nil
		}
		f.Instance = instance
		return true, nil
	case "tab", "backtab", "up", "down":
		if f.Method == deviceagent.Browser {
			f.Method = deviceagent.DeviceCode
		} else {
			f.Method = deviceagent.Browser
		}
	case "left":
		f.at = tui.MoveGrapheme(value, f.at, -1)
	case "right":
		f.at = tui.MoveGrapheme(value, f.at, 1)
	case "home", "ctrl-a":
		f.at = 0
	case "end", "ctrl-e":
		f.at = len(value)
	case "delete", "ctrl-d":
		f.Instance = value[:f.at] + value[tui.MoveGrapheme(value, f.at, 1):]
	case "ctrl-k":
		f.Instance = value[:f.at]
	case "ctrl-u", "backspace", "ctrl-w":
		start := 0
		if k.Code == "backspace" {
			start = tui.MoveGrapheme(value, f.at, -1)
		}
		if k.Code == "ctrl-w" {
			start = tui.MoveWord(value, f.at, -1)
		}
		f.Instance = value[:start] + value[f.at:]
		f.at = start
	case "text", "paste":
		text := tui.SingleLine(k.Text)
		f.Instance = value[:f.at] + text + value[f.at:]
		f.at += len(text)
	}
	return false, nil
}

func Prompt(in, out *os.File) func(context.Context, string, string) (string, string, error) {
	if in == nil || out == nil || !term.IsTerminal(int(in.Fd())) || !term.IsTerminal(int(out.Fd())) || os.Getenv("TERM") == "dumb" {
		return nil
	}
	return func(ctx context.Context, instance, method string) (string, string, error) {
		form := New(instance, method)
		err := form.run(ctx, in, out)
		return form.Instance, form.Method, err
	}
}

func (f *Form) run(ctx context.Context, in, out *os.File) (err error) {
	restore, err := tui.SetupTerminal(in, out)
	if err != nil {
		return err
	}
	_, noColor := os.LookupEnv("NO_COLOR")
	screen := tui.Screen{Output: out, Color: !noColor}
	screen.Buffer.WriteString("\x1b[?2004h")
	defer func() { err = errors.Join(err, screen.Finish(""), restore()) }()
	ctx, cancel := context.WithCancel(ctx)
	keys := make(chan tui.Key)
	failure := make(chan error, 1)
	resize := make(chan os.Signal, 1)
	stop := tui.ResizeEvents(resize)
	defer stop()
	go tui.ReadInput(ctx, in, keys, failure, resize, nil)
	defer func() {
		cancel()
		for range keys {
		}
	}()
	for {
		screen.Width, screen.Height, err = term.GetSize(int(out.Fd()))
		if err != nil {
			return err
		}
		if err = screen.Paint(screen.Fit(f.Layout(&screen, Help))); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-resize:
		case k, ok := <-keys:
			if !ok {
				select {
				case err := <-failure:
					return err
				default:
					return io.EOF
				}
			}
			if done, err := f.Key(k); done || err != nil {
				return err
			}
		}
	}
}
