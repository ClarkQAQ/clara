package checkpoint

import (
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/devices/cloud"
)

func DesktopUnknownStatus() string {
	return host.StoredStatus(device.DesktopOutcomeUnknown, "The device may have executed this request. Check the device and any partial output before confirming. Do not repeat the operation until verified.")
}
