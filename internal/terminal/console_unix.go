//go:build unix

package terminal

import (
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"
)

func setupTerminal(in, _ *os.File) (func() error, error) {
	state, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return nil, err
	}
	return func() error { return term.Restore(int(in.Fd()), state) }, nil
}

func resizeEvents(resizes chan os.Signal) func() {
	signal.Notify(resizes, syscall.SIGWINCH)
	return func() { signal.Stop(resizes) }
}
