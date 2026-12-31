package cli

import "context"

// RunDeviceTray is the Windows File Explorer entry point.
func RunDeviceTray(ctx context.Context) error {
	return runCloud(ctx, arguments{command: "device"}, nil, nil)
}
