package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"clara/pkg/tool/terminal"
)

//go:generate go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -manifest clara-code.exe.manifest
//go:generate go run github.com/akavel/rsrc@v0.10.2 -arch arm64 -manifest clara-code.exe.manifest

type codeRunner func(context.Context, []string, *os.File, *os.File, *os.File, string) error

var version = "dev"

func main() {
	if terminal.RunHost() {
		return
	}
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if runtime.GOOS != "windows" {
		signals = append(signals, syscall.SIGHUP)
	}
	ctx, stop := signal.NotifyContext(context.Background(), signals...)
	defer stop()
	if len(os.Args) == 1 && runFromExplorer(ctx) {
		return
	}
	run, args := runCode, os.Args[1:]
	if len(args) > 0 && commands[args[0]] != nil {
		run, args = commands[args[0]], args[1:]
	}
	if err := run(ctx, args, os.Stdin, os.Stdout, os.Stderr, version); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "clara-code:", err)
		os.Exit(1)
	}
}
