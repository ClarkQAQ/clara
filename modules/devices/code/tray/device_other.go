//go:build !darwin && !linux && !windows

package tray

import (
	"context"
	"fmt"
	"io"

	"clara/internal/selected/devices/code"
)

func Run(ctx context.Context, connector *deviceagent.Connector, stderr io.Writer) error {
	return connector.ServeForeground(ctx, func(link deviceagent.LoginLink) { PrintLoginLink(stderr, link) }, func(state deviceagent.State) {
		fmt.Fprintln(stderr, state)
	})
}
