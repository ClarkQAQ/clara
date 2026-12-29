//go:build unix

package process

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/creack/pty"
)

func configureProcess(command *exec.Cmd) {
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.Setpgid = true
}

func killProcess(process *os.Process) error {
	err := syscall.Kill(-process.Pid, syscall.SIGKILL)
	if err != nil && err != syscall.ESRCH {
		return fmt.Errorf("kill process group %d: %w", process.Pid, err)
	}
	return nil
}

type ptyInput struct {
	*os.File
	pid int
}

func startTerminal(command *exec.Cmd, spec Spec, output io.Writer) (io.WriteCloser, func(), error) {
	cols, rows := TerminalSize(spec.Cols, spec.Rows)
	terminal, err := pty.StartWithSize(command, &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)})
	if err != nil {
		return nil, nil, err
	}
	done := make(chan struct{})
	go func() { _, _ = io.Copy(output, terminal); close(done) }()
	return &ptyInput{File: terminal, pid: command.Process.Pid}, func() {
		timer := time.NewTimer(500 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		}
		_ = terminal.Close()
	}, nil
}

func DetachTerminal(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func ResizeTerminal(input io.WriteCloser, cols, rows int) error {
	file, ok := input.(*ptyInput)
	if !ok {
		return os.ErrInvalid
	}
	return pty.Setsize(file.File, &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)})
}
