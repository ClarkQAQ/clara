// Package hash implements the `hash` shell built-in.
// Stub: accepts any arguments and exits 0. mvdan/sh may
// shadow the bare name; the registered version is reachable via
// /bin/hash.
package hash

import (
	"context"

	"clara-cloud/pkg/go-bash/command"
	"clara-cloud/pkg/go-bash/internal/builtinutil"
)

const usage = "hash [ARG...]"

// New returns the hash command.
func New() command.Command { return command.Define("hash", run) }

func run(_ context.Context, args []string, c *command.Context) command.Result {
	for _, a := range args[1:] {
		if a == "--help" {
			builtinutil.PrintHelp(c.Stdout, "Usage: "+usage+"\n")
			return command.Result{ExitCode: 0}
		}
	}
	return command.Result{ExitCode: 0}
}

func init() { command.RegisterBuiltin(New()) }
