package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"clara/internal/agentfs"
	"clara/internal/device"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/errs"
)

type Terminals struct {
	Account, Root string
	Devices       *device.Service
	Cwd           func() string
}

func (t Terminals) ValidateOpen(cwd string) error {
	target, err := agentfs.ResolveWorkspace(cwd, t.Cwd(), t.Root)
	if err != nil {
		return err
	}
	if target.Scheme == "local" {
		return errLocalShell
	}
	if t.Devices == nil || target.Scheme != "device" && !t.Devices.SSHEnabled() {
		return agentfs.ErrWorkspaceUnavailable
	}
	return nil
}

func (t Terminals) Exchange(ctx context.Context, req tool.TerminalRequest) (tool.TerminalFrame, error) {
	var frame tool.TerminalFrame
	target, err := agentfs.ResolveWorkspace(req.Cwd, t.Cwd(), t.Root)
	if err != nil {
		return frame, err
	}
	if target.Scheme == "local" {
		// Retire saved virtual windows in place without interpreting their old state.
		switch req.Op {
		case "read", "resize", "close", "detach":
			return frame, nil
		default:
			return frame, errLocalShell
		}
	}
	if t.Devices == nil {
		return frame, errs.New(errs.CodeForbidden, "remote terminals are unavailable in this workspace")
	}
	req.Cwd = target.Path
	if target.Scheme == "device" {
		frame, err = t.Devices.DesktopTerminal(ctx, t.Account, target.Alias, req)
	} else {
		target.Scheme = "ssh"
		frame, err = t.Devices.SSHTerminal(ctx, t.Account, target.Alias, req)
	}
	frame.Cwd = target.String()
	if errors.Is(err, device.ErrSSHDisabled) {
		return frame, errs.Wrap(errs.CodeForbidden, "SSH terminals disabled", agentfs.ErrWorkspaceUnavailable)
	}
	return frame, err
}

// Child tasks share the window registry but choose new windows from their own pwd.
func ChildTerminals(manager *tool.TerminalManager, files agentfs.Files) []tool.Tool {
	items := manager.Tools()
	for i, item := range items {
		if item.Info().Name == "clara__terminal__open" {
			items[i] = childOpen{Tool: item, files: files}
			break
		}
	}
	return items
}

type childOpen struct {
	tool.Tool
	files agentfs.Files
}

func (o childOpen) Run(ctx context.Context, call model.ToolCall) (tool.Result, error) {
	input := map[string]json.RawMessage{}
	if call.Input != "" && (json.Unmarshal([]byte(call.Input), &input) != nil || input == nil) {
		return o.Tool.Run(ctx, call)
	}
	var cwd string
	if raw, ok := input["cwd"]; ok && (json.Unmarshal(raw, &cwd) != nil || cwd == "" || strings.HasPrefix(cwd, "~")) {
		return o.Tool.Run(ctx, call)
	}
	target, err := agentfs.ResolveWorkspace(cwd, o.files.CwdSource(), o.files.LocalRoot)
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	input["cwd"], _ = json.Marshal(target.String())
	raw, err := json.Marshal(input)
	if err != nil {
		return tool.Result{}, err
	}
	call.Input = string(raw)
	return o.Tool.Run(ctx, call)
}
