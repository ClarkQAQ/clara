package checkpoint

import (
	"clara/internal/agent/host"
	"clara/internal/device"
)

func DesktopUnknownStatus() string {
	return host.StoredStatus(device.DesktopOutcomeUnknown, "The device may have executed this request. Check the device and any partial output before confirming. Do not repeat the operation until verified.")
}
