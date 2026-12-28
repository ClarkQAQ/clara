//go:build !darwin && !linux

package tool

import "io"

func terminalForeground(io.WriteCloser, bool) (string, bool) { return "", true }
