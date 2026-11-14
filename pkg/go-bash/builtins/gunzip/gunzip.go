// Package gunzip implements the `gunzip` built-in — gzip with the
// decompress mode as the default. The spec Wave F.
package gunzip

import (
	"context"

	"clara-cloud/pkg/go-bash/builtins/gzip"
	"clara-cloud/pkg/go-bash/command"
)

// New returns the gunzip command.
func New() command.Command { return command.Define("gunzip", run) }

func run(_ context.Context, args []string, c *command.Context) command.Result {
	return gzip.Run(c, args, gzip.ModeDecompress)
}

func init() { command.RegisterBuiltin(New()) }
