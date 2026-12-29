//go:build !unix && !windows

package process

import (
	"clara/pkg/util/errs"
	"io"
	"os"
	"os/exec"
)

func configureProcess(*exec.Cmd) {}

func killProcess(process *os.Process) error {
	return process.Kill()
}

func startTerminal(*exec.Cmd, Spec, io.Writer) (io.WriteCloser, func(), error) {
	return nil, nil, errs.New(errs.CodeUnsupported, "local PTY is unavailable on this platform")
}

func DetachTerminal(*exec.Cmd)                      {}
func ResizeTerminal(io.WriteCloser, int, int) error { return errs.ErrUnsupported }
