package tools

import (
	"context"
	"errors"

	"clara/internal/agent/prompts"
	"clara/internal/agentfs"
	"clara/internal/device"
	"clara/pkg/model"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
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

func Pwd(files agentfs.Files, set func(context.Context, string) error) tool.Tool {
	description := func(ssh bool) string {
		return prompts.MustRender("tool-pwd", struct{ Remote, SSH bool }{files.RemoteAllowed, ssh})
	}
	pwd := tool.Func(tool.Definition{Name: "pwd", OutputSchema: tool.TextSchema(), Description: description(false), Effects: []tool.Effect{tool.EffectState}},
		func(ctx context.Context, in struct {
			Path string `json:"path,omitempty"`
		}) (tool.Result, error) {
			current := files.CwdSource()
			if in.Path == "" {
				if agentfs.IsSSHWorkspace(current) && (!files.RemoteAllowed || !files.Devices.SSHEnabled()) {
					return tool.Result{}, agentfs.ErrWorkspaceUnavailable
				}
				return tool.TextResult(current), nil
			}
			target, err := agentfs.ResolveWorkspace(in.Path, current, files.LocalRoot)
			if err != nil {
				return tool.Result{}, err
			}
			if target.Scheme == "ssh" {
				target.Scheme = "sftp"
			}
			value := target.String()
			entry, err := files.Stat(ctx, corefs.Path(value))
			if err != nil {
				return tool.Result{}, err
			}
			if !entry.IsDir {
				return tool.Result{}, errors.New("path must name a directory")
			}
			if err := set(ctx, value); err != nil {
				return tool.Result{}, err
			}
			return tool.TextResult(value), nil
		})
	if !files.RemoteAllowed {
		return pwd
	}
	return workspaceTool{Tool: pwd, devices: files.Devices, sshDescription: description(true)}
}
