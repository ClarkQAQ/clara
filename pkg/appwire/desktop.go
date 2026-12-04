package appwire

import "encoding/json"

const DesktopVersion = 1

const (
	DesktopRequestMaxBytes = 24 << 20
	DesktopResultMaxBytes  = 8 << 20
)

// DesktopEnvelope carries a single request or response on the device connection.
type DesktopEnvelope struct {
	Version int             `json:"version"`
	ID      string          `json:"id"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *DesktopError   `json:"error,omitempty"`
}

type DesktopError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type DesktopDevice struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Online     bool   `json:"online"`
	LastSeenAt int64  `json:"last_seen_at"`
}

type DesktopDevices struct {
	Devices []DesktopDevice `json:"devices"`
}

type DesktopCall struct {
	DeviceID  string          `json:"device_id"`
	RequestID string          `json:"request_id"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
}
