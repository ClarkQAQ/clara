//go:build unix

package tui

import (
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"
)

func SetupTerminal(in, _ *os.File) (func() error, error) {
	state, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return nil, err
	}
	return func() error { return term.Restore(int(in.Fd()), state) }, nil
}

func ResizeEvents(resizes chan os.Signal) func() {
	signal.Notify(resizes, syscall.SIGWINCH)
	return func() { signal.Stop(resizes) }
}
