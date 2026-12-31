//go:build !darwin && !linux && !windows

package cli

import (
	"context"
	"fmt"
	"io"

	"clara/internal/deviceagent"
)

func runDevice(ctx context.Context, connector *deviceagent.Connector, stderr io.Writer) error {
	return connector.ServeForeground(ctx, func(address string) { printLoginURL(stderr, address) }, func(state deviceagent.State) {
		fmt.Fprintln(stderr, state)
	})
}
