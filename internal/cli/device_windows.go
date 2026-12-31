package cli

import (
	"context"

	"golang.org/x/sys/windows"
)

// RunDeviceTray is the Windows File Explorer entry point.
func RunDeviceTray(ctx context.Context) error {
	return runCloud(ctx, arguments{command: "device"}, nil, nil)
}

func hasDesktop(context.Context) bool {
	return windows.GetShellWindow() != 0
}
