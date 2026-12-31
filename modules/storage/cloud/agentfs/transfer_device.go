package agentfs

import (
	"context"

	"clara/pkg/appwire/desktop"
)

// Check both publication and source retirement before writing. A read-only
// copy source can still use the original desktop protocol.
func (f Files) checkDeviceTransfer(ctx context.Context, source, destination Target, move bool) error {
	check := func(target Target, removeSource bool) error {
		if target.Scheme == "container" {
			if f.Devices == nil || f.Devices.Containers == nil {
				return ErrWorkspaceUnavailable
			}
			return f.Devices.Containers.Writable(ctx, f.Account, target.Alias)
		}
		if target.Scheme != "device" {
			return nil
		}
		files, close, err := target.DeviceFiles(ctx, f.Devices, f.Account)
		if err != nil {
			return err
		}
		defer close()
		return desktop.CheckTransfer(files, removeSource)
	}
	if move && (source.Scheme != destination.Scheme || source.Alias != destination.Alias) {
		if err := check(source, true); err != nil {
			return err
		}
	}
	return check(destination, false)
}
