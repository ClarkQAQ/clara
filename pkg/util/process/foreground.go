//go:build darwin || linux

package process

import (
	"io"

	"golang.org/x/sys/unix"
)

// Foreground reports the foreground job and whether its identity is unknown.
// With stop set, it also terminates an active foreground group distinct from the shell.
func Foreground(input io.WriteCloser, stop bool) (string, bool) {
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
