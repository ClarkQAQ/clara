package shell

import (
	"clara/internal/selected/devices/cloud"
	"clara/pkg/model"
	"clara/pkg/tool"
)

// Each model request reflects the current SSH setting, even within a run.
type workspaceTool struct {
	tool.Tool
	devices        *device.Service
	sshDescription string
}

func (t workspaceTool) Info() model.ToolInfo {
	info := t.Tool.Info()
	if t.devices.SSHEnabled() {
		info.Description = t.sshDescription
	}
	return info
}
