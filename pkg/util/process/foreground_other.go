//go:build !darwin && !linux

package process

import "io"

func Foreground(io.WriteCloser, bool) (string, bool) { return "", true }
