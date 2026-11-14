// Package zcat implements the `zcat` built-in — `gunzip -c` shorthand.
// The spec Wave F.
package zcat

import (
	"context"

	"clara-cloud/pkg/go-bash/builtins/gzip"
	"clara-cloud/pkg/go-bash/command"
)

// New returns the zcat command.
func New() command.Command { return command.Define("zcat", run) }

func run(_ context.Context, args []string, c *command.Context) command.Result {
	return gzip.Run(c, args, gzip.ModeZcat)
}

func init() { command.RegisterBuiltin(New()) }
