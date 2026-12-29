//go:build !windows

package process

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"
)

func ResolveShell() (string, error) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	return shell, nil
}

// Start returns stdin, a wait function and a process tree termination function.
// Call wait once to drain the output and release the process.
func Start(ctx context.Context, shell string, spec Spec, output io.Writer) (io.WriteCloser, func() (int, error), func() error, error) {
	args := []string{"-lc", spec.Command}
	if spec.Interactive {
		args = []string{"-i"}
	}
	command := exec.CommandContext(ctx, shell, args...)
	command.Dir = spec.Workdir
	command.Env = environment(spec.Env)
	if spec.OneShot {
		return startOneShot(command, output, spec.OnShellExit)
	}
	command.WaitDelay = 2 * time.Second
	stdin, drain, err := startProcess(command, spec, output)
	if err != nil {
		return nil, nil, nil, err
	}
	wait := func() (int, error) {
		err := command.Wait()
		drain()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), nil
		}
		return 0, err
	}
	return stdin, wait, func() error { return killProcess(command.Process) }, nil
}

// Wait for inherited stdout/stderr even if the shell exits first. Owning the
// pipe lets cancellation interrupt a read from a detached descendant as well.
func startOneShot(command *exec.Cmd, output io.Writer, onExit func()) (io.WriteCloser, func() (int, error), func() error, error) {
	configureProcess(command)
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, err
	}
	defer writer.Close()
	stdin, err := command.StdinPipe()
	if err != nil {
		return nil, nil, nil, errors.Join(err, reader.Close())
	}
	command.Stdout, command.Stderr = writer, writer
	if err := command.Start(); err != nil {
		return nil, nil, nil, errors.Join(err, reader.Close(), stdin.Close())
	}
	drained := make(chan error, 1)
	go func() {
		_, err := io.Copy(output, reader)
		if errors.Is(err, os.ErrClosed) {
			err = nil
		}
		drained <- err
	}()
	wait := func() (int, error) {
		err := command.Wait()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = nil
		}
		if onExit != nil {
			onExit()
		}
		drainErr := <-drained
		_ = reader.Close()
		return command.ProcessState.ExitCode(), errors.Join(err, drainErr)
	}
	kill := func() error {
		err := killProcess(command.Process)
		_ = reader.Close()
		return err
	}
	return stdin, wait, kill, nil
}

func startProcess(command *exec.Cmd, spec Spec, output io.Writer) (io.WriteCloser, func(), error) {
	if spec.TTY {
		return startTerminal(command, spec, output)
	}
	configureProcess(command)
	stdin, err := command.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	command.Stdout, command.Stderr = output, output
	if err := command.Start(); err != nil {
		return nil, nil, errors.Join(err, stdin.Close())
	}
	return stdin, func() {}, nil
}
