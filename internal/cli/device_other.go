//go:build !darwin && !linux && !windows

package cli

import (
	"context"
	"fmt"
	"io"

	"clara/internal/deviceagent"
)

func runDevice(ctx context.Context, home string, stderr io.Writer) error {
	return deviceagent.Run(ctx, home, func(address string) { printLoginURL(stderr, address) }, func(state deviceagent.State) {
		fmt.Fprintln(stderr, state)
	})
}
