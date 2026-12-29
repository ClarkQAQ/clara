package cli

import (
	"context"

	"clara/internal/setting"
	"golang.org/x/sys/windows"
)

// RunDeviceTray is the Windows File Explorer entry point.
func RunDeviceTray(ctx context.Context) error {
	home, err := setting.Home()
	if err != nil {
		return err
	}
	timeouts, err := setting.UserTimeouts(home, nil)
	if err != nil {
		return err
	}
	return runDevice(timeouts.Context(ctx), home, nil)
}

func hasDesktop(context.Context) bool {
	return windows.GetShellWindow() != 0
}
