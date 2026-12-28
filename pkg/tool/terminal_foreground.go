//go:build darwin || linux

package tool

import (
	"io"

	"golang.org/x/sys/unix"
)

// The foreground job can live in another process group from its login shell.
func terminalForeground(input io.WriteCloser, stop bool) (string, bool) {
	terminal, ok := input.(*ptyInput)
	if !ok {
		return "", true
	}
	group, err := unix.IoctlGetInt(int(terminal.Fd()), unix.TIOCGPGRP)
	if err != nil || group <= 0 {
		return "", true
	}
	if group == terminal.pid {
		return "", false
	}
	if stop {
		_ = unix.Kill(-group, unix.SIGKILL)
		return "", true
	}
	name := foregroundName(group)
	return name, name == ""
}
