// Package shell routes Cloud commands to devices, SSH hosts and containers.
package shell

import (
	"context"
	"errors"
	"time"

	"clara/internal/apperror"
	"clara/internal/selected/chat/cloud/prompts"
	"clara/internal/selected/devices/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/core"
	"clara/pkg/tool"
	shelltool "clara/pkg/tool/shell"
	"clara/pkg/util/errs"
)

var ErrLocalShell = errs.New(errs.CodeUnsupported, "Cloud workspaces support file tools only. Pass a device, SSH or container URI as cwd.")

func New(files agentfs.Files) tool.Tool {
	limits := files.Store.Limits()
	description := func(ssh bool) string {
		return prompts.MustRender("tool-shell", struct {
			SSH                        bool
			OutputBytes                int
			SSHTimeout, DesktopTimeout time.Duration
		}{ssh, limits.OutputBytes, limits.ToolTimeout, limits.ToolTimeout})
	}
	run := func(ctx context.Context, script, cwd string, requested time.Duration) (tool.Result, error) {
		target, err := agentfs.ResolveWorkspace(cwd, files.CwdSource(), files.LocalRoot)
		if err != nil {
			return tool.Result{}, err
		}
		if target.Scheme == "local" {
			return tool.Result{}, ErrLocalShell
		}
		if !files.RemoteAllowed || files.Devices == nil {
			return tool.Result{}, agentfs.ErrWorkspaceUnavailable
		}
		timeout := limits.ToolTimeout
		if requested > 0 && requested < timeout {
			timeout = requested
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		if d, ok := ctx.Deadline(); ok {
			timeout = min(timeout, time.Until(d))
			if timeout <= 0 {
				return tool.Result{}, context.DeadlineExceeded
			}
		}
		spec := shelltool.Spec{Command: script, OneShot: true, Workdir: target.Path, Timeout: timeout, MaxOutput: limits.OutputBytes}
		if zone := agentfs.Timezone(ctx); zone != nil {
			spec.Env = map[string]string{"TZ": zone.String()}
		}
		if target.Scheme == "container" {
			if files.Devices.Containers == nil {
				return tool.Result{}, agentfs.ErrWorkspaceUnavailable
			}
			result, err := files.Devices.Containers.Command(ctx, files.Account, target.Alias, spec)
			return desktopCommandResult(ctx, result, err)
		}
		if target.Scheme == "device" {
			result, err := files.Devices.DesktopCommand(ctx, files.Account, target.Alias, spec)
			result.Timeout = timeout
			return desktopCommandResult(ctx, result, err)
		}
		runner, err := files.Devices.Runner(ctx, files.Account, target.Alias)
		if errors.Is(err, device.ErrSSHDisabled) {
			return tool.Result{}, agentfs.ErrWorkspaceUnavailable
		}
		if err != nil {
			return tool.Result{}, err
		}
		process, err := runner.Start(ctx, spec)
		if err != nil {
			return tool.Result{}, err
		}
		return shelltool.Wait(ctx, process, timeout)
	}
	shell := shelltool.WithOptions(description(false), limits.ToolTimeout, run)
	return workspaceTool{Tool: shell, devices: files.Devices, sshDescription: description(true)}
}

func desktopCommandResult(ctx context.Context, result shelltool.CommandResult, err error) (tool.Result, error) {
	if errs.IsCode(err, errs.CodeUnsupported) && result.Output == "" {
		return tool.ErrorResult(err.Error()), nil
	}
	if _, ok := apperror.Details(err); !ok {
		return result.ShellResult(ctx, err)
	}
	header := err.Error() + "\n"
	details := shelltool.Details{ExitCode: result.ExitCode, Incomplete: true, Cancelled: errors.Is(ctx.Err(), context.Canceled), TimedOut: result.TimedOut, StreamError: result.StreamError}
	output := result.PlainOutput()
	out := details.Attach(ctx, tool.ErrorResult(header+output), output)
	out.StatusBytes = len(header)
	// Stop may have canceled the request. Persist the received bytes without
	// reissuing the command or losing the remaining pages.
	if ctx.Err() != nil && core.ToolLimitsFrom(ctx).Store != nil {
		out = core.PageToolResult(context.WithoutCancel(ctx), out)
	}
	return out, nil
}
