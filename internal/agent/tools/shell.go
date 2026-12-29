package tools

import (
	"context"
	"errors"
	"time"

	"clara/internal/agent/prompts"
	"clara/internal/agentfs"
	"clara/internal/apperror"
	"clara/internal/device"
	"clara/pkg/core"
	"clara/pkg/tool"
	"clara/pkg/util/errs"
)

var errLocalShell = errs.New(errs.CodeUnsupported, "Cloud workspaces support file tools only. Use pwd to select a directory on a connected host before running commands.")

func Shell(files agentfs.Files) tool.Tool {
	limits := files.Store.Limits()
	description := func(ssh bool) string {
		return prompts.MustRender("tool-shell", struct {
			SSH                        bool
			OutputBytes                int
			SSHTimeout, DesktopTimeout time.Duration
		}{ssh, limits.OutputBytes, limits.SSHCommandTimeout, limits.DesktopCommandTimeout})
	}
	run := func(ctx context.Context, script string, requested time.Duration) (tool.Result, error) {
		target, err := agentfs.ResolveWorkspace("", files.CwdSource(), files.LocalRoot)
		if err != nil {
			return tool.Result{}, err
		}
		if target.Scheme == "local" {
			return tool.Result{}, errLocalShell
		}
		if !files.RemoteAllowed || files.Devices == nil {
			return tool.Result{}, agentfs.ErrWorkspaceUnavailable
		}
		timeout := limits.SSHCommandTimeout
		if target.Scheme == "device" {
			timeout = limits.DesktopCommandTimeout
		}
		if requested > 0 {
			timeout = min(timeout, requested)
		}
		spec := tool.Spec{Command: script, OneShot: true, Workdir: target.Path, Timeout: timeout, MaxOutput: limits.OutputBytes}
		if zone := agentfs.Timezone(ctx); zone != nil {
			spec.Env = map[string]string{"TZ": zone.String()}
		}
		if target.Scheme == "device" {
			result, err := files.Devices.DesktopCommand(ctx, files.Account, target.Alias, spec)
			result.Timeout = timeout
			return desktopCommandResult(ctx, result, err)
		}
		if requested > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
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
		return tool.WaitShell(ctx, process, timeout)
	}
	timeout := max(limits.SSHCommandTimeout, limits.DesktopCommandTimeout) + time.Minute
	shell := tool.ShellWithOptions(description(false), timeout, run)
	return workspaceTool{Tool: shell, devices: files.Devices, sshDescription: description(true)}
}

func desktopCommandResult(ctx context.Context, result tool.CommandResult, err error) (tool.Result, error) {
	if errs.IsCode(err, errs.CodeUnsupported) && result.Output == "" {
		return tool.ErrorResult(err.Error()), nil
	}
	if _, ok := apperror.Details(err); !ok {
		return result.ShellResult(ctx, err)
	}
	header := err.Error() + "\n"
	details := tool.ShellDetails{ExitCode: result.ExitCode, Incomplete: true, Cancelled: errors.Is(ctx.Err(), context.Canceled), TimedOut: result.TimedOut, StreamError: result.StreamError}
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
