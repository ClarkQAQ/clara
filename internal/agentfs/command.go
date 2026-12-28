package agentfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"

	"clara/internal/agent/prompts"
	"clara/internal/apperror"
	"clara/internal/blob"
	"clara/internal/device"
	"clara/internal/runtimesettings"
	"clara/pkg/core"
	gobash "clara/pkg/go-bash"
	"clara/pkg/go-bash/builtins/ln"
	"clara/pkg/go-bash/builtins/mv"
	"clara/pkg/go-bash/command"
	bashfs "clara/pkg/go-bash/fs"
	"clara/pkg/go-bash/fs/memfs"
	"clara/pkg/go-bash/fs/mountfs"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/errs"
)

var shellRuntimeDirs = [...]string{"/tmp", "/proc", "/dev", "/etc", "/bin", "/usr"}

// Tools can outlive a settings change within the same run.
type WorkspaceTool struct {
	tool.Tool
	Devices        *device.Service
	SSHDescription string
}

func (t WorkspaceTool) Info() model.ToolInfo {
	info := t.Tool.Info()
	if t.Devices.SSHEnabled() {
		info.Description = t.SSHDescription
	}
	return info
}

type CommandOptions struct {
	Remote        bool
	FFmpegEnabled bool
}

type commandPromptData struct {
	Remote, SSH                              bool
	LocalCommandLimit, OutputBytes           int
	LocalTimeout, SSHTimeout, DesktopTimeout time.Duration
	RuntimeDirs                              string
}

func renderCommandDescription(remote, ssh bool, limits runtimesettings.Limits) string {
	return prompts.MustRender("tool-bash", commandPromptData{
		Remote: remote, SSH: ssh, LocalCommandLimit: limits.CommandCount, OutputBytes: limits.OutputBytes,
		LocalTimeout: limits.LocalCommandTimeout, SSHTimeout: limits.SSHCommandTimeout, DesktopTimeout: limits.DesktopCommandTimeout,
		RuntimeDirs: strings.Join(shellRuntimeDirs[:], ", "),
	})
}

func (opts CommandOptions) localCommands() []command.Name {
	if opts.FFmpegEnabled {
		return nil
	}
	builtins := command.DefaultBuiltins()
	names := make([]command.Name, 0, len(builtins))
	for _, builtin := range builtins {
		if name := builtin.Name(); name != "ffmpeg" && name != "ffprobe" {
			names = append(names, name)
		}
	}
	return names
}

func BashTool(namespace Namespace, devices *device.Service, cwd func() string, opts CommandOptions) tool.Tool {
	limits := namespace.Store.Limits()
	commands := opts.localCommands()
	run := func(ctx context.Context, script string, requested time.Duration) (tool.Result, error) {
		target, err := ResolveWorkspace("", cwd(), namespace.Root)
		if err != nil {
			return tool.Result{}, err
		}
		timeout := limits.LocalCommandTimeout
		switch target.Scheme {
		case "ssh", "sftp":
			timeout = limits.SSHCommandTimeout
		case "device":
			timeout = limits.DesktopCommandTimeout
		}
		if requested > 0 {
			timeout = min(timeout, requested)
		}
		spec := tool.Spec{Command: script, OneShot: true, Workdir: target.Path, Timeout: timeout, MaxOutput: limits.OutputBytes}
		if zone := timezone(ctx); zone != nil {
			spec.Env = map[string]string{"TZ": zone.String()}
		}
		if target.Scheme == "local" {
			return runBash(ctx, namespace, spec, commands, limits.CommandCount)
		}
		if !opts.Remote {
			return tool.Result{}, fmt.Errorf("remote commands are unavailable in this workspace")
		}
		if target.Scheme == "device" {
			result, err := devices.DesktopCommand(ctx, namespace.Account, target.Alias, spec)
			result.Timeout = timeout
			return desktopCommandResult(ctx, result, err)
		}
		if requested > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		runner, err := devices.Runner(ctx, namespace.Account, target.Alias)
		if err != nil {
			return tool.Result{}, workspaceError(err)
		}
		process, err := runner.Start(ctx, spec)
		if err != nil {
			return tool.Result{}, workspaceError(err)
		}
		return tool.WaitBash(ctx, process, timeout)
	}
	timeout := max(limits.LocalCommandTimeout, limits.SSHCommandTimeout, limits.DesktopCommandTimeout) + time.Minute
	bash := tool.BashWithOptions(renderCommandDescription(opts.Remote, false, limits), timeout, run)
	if opts.Remote {
		return WorkspaceTool{Tool: bash, Devices: devices, SSHDescription: renderCommandDescription(true, true, limits)}
	}
	return bash
}

func desktopCommandResult(ctx context.Context, result tool.CommandResult, err error) (tool.Result, error) {
	if errs.IsCode(err, errs.CodeUnsupported) && result.Output == "" {
		return tool.ErrorResult(err.Error()), nil
	}
	if _, ok := apperror.Details(err); !ok {
		return result.BashResult(ctx, err)
	}
	header := err.Error() + "\n"
	details := tool.BashDetails{ExitCode: result.ExitCode, Incomplete: true, Cancelled: errors.Is(ctx.Err(), context.Canceled), TimedOut: result.TimedOut, StreamError: result.StreamError}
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

// Pipelines can write stdout and stderr concurrently. Keep both destinations
// in the same order so the saved text exactly matches the live stream.
type workspaceCommandOutput struct {
	mu       sync.Mutex
	combined io.Writer
}

func (o *workspaceCommandOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.combined.Write(p)
}

func runBash(ctx context.Context, namespace Namespace, spec tool.Spec, commands []command.Name, commandLimit int) (tool.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, spec.Timeout)
	defer cancel()
	runner, err := workspaceBash(ctx, namespace, spec.Workdir, spec.Env, commands, commandLimit)
	if err != nil {
		return tool.Result{}, err
	}
	var output strings.Builder
	stream := tool.NewBashStream(ctx)
	writer := &workspaceCommandOutput{combined: io.MultiWriter(&output, stream)}
	result, err := runner.Exec(ctx, spec.Command, gobash.ExecOptions{Cwd: spec.Workdir, Stdout: writer, Stderr: writer})
	command := tool.CommandResult{Output: output.String(), ExitCode: result.ExitCode, TimedOut: ctx.Err() == context.DeadlineExceeded, Timeout: spec.Timeout}
	if streamErr := stream.Close(); streamErr != nil {
		command.StreamError = streamErr.Error()
	}
	return command.BashResult(ctx, err)
}

func workspaceBash(ctx context.Context, namespace Namespace, cwd string, env map[string]string, commands []command.Name, commandLimit int) (*gobash.Bash, error) {
	base := BashFS{Context: ctx, Namespace: namespace, versions: new(sync.Map)}
	workspace, err := mountfs.New(mountfs.Options{Base: base})
	if err != nil {
		return nil, err
	}
	for _, name := range shellRuntimeDirs {
		if err := workspace.Mount(name, memfs.New()); err != nil {
			return nil, err
		}
	}
	stat, err := workspace.Stat(cwd)
	if err != nil || !stat.IsDir() {
		return nil, fmt.Errorf("workdir does not exist or is not a directory")
	}
	// The host pages the complete output, so disable go-bash's cumulative output cap.
	outputLimit := 0
	// Let go-bash seed its runtime-only directories without writing its home
	// skeleton into the account workspace.
	if err := workspace.Mount("/home", memfs.New()); err != nil {
		return nil, err
	}
	shellEnv := map[string]string{"HOME": namespace.workspacePath(), "PATH": "/bin:/usr/bin"}
	for name, value := range env {
		shellEnv[name] = value
	}
	runner, err := gobash.New(gobash.BashOptions{FS: shellWorkspace{FileSystem: workspace, namespace: base.Namespace, ctx: ctx},
		Env:             shellEnv,
		Commands:        commands,
		CustomCommands:  []command.Command{safeMove(), safeLink()},
		ExecutionLimits: &gobash.ExecutionLimits{MaxOutputSize: &outputLimit, MaxCommandCount: &commandLimit, MaxLoopIterations: &commandLimit}})
	if err != nil {
		return nil, err
	}
	if err := workspace.Unmount("/home"); err != nil {
		return nil, err
	}
	return runner, nil
}

type shellWorkspace struct {
	bashfs.FileSystem
	namespace Namespace
	ctx       context.Context
}

func runtimePath(name string) bool {
	for _, root := range shellRuntimeDirs {
		if pathIn(name, root) {
			return true
		}
	}
	return false
}

func (w shellWorkspace) Rename(from, to string) error {
	return w.rename(from, to, false)
}

func (w shellWorkspace) rename(from, to string, overwrite bool) error {
	var runtime bool
	for _, name := range []string{from, to} {
		clean, err := blob.Clean(absolute(name))
		if err != nil {
			return err
		}
		if runtimePath(clean) {
			if slices.Contains(shellRuntimeDirs[:], clean) {
				return fs.ErrPermission
			}
			runtime = true
			continue
		}
		entry, err := w.namespace.lookup(clean)
		if err != nil {
			return err
		}
		if entry.protected {
			return fs.ErrPermission
		}
	}
	if overwrite && !runtime {
		return w.namespace.rename(w.ctx, absolute(from), absolute(to), true)
	}
	return w.FileSystem.Rename(from, to)
}

func (w shellWorkspace) Link(from, to string) error {
	if !runtimePath(bashfs.Clean(absolute(from))) || !runtimePath(bashfs.Clean(absolute(to))) {
		return fs.ErrPermission
	}
	return w.FileSystem.Link(from, to)
}

// The upstream mv tries to delete an existing target before renaming. Record
// that it chose to overwrite and leave both operations to the storage transaction.
func safeMove() command.Command {
	builtin := mv.New()
	return command.Define("mv", func(ctx context.Context, args []string, c *command.Context) command.Result {
		local := *c
		local.FS = &moveFS{FileSystem: c.FS}
		return builtin.Execute(ctx, args, &local)
	})
}

type moveFS struct {
	bashfs.FileSystem
	replace string
}

func (f *moveFS) RemoveAll(target string) error {
	f.replace = target
	return nil
}

func (f *moveFS) Rename(from, to string) error {
	overwrite := f.replace == to
	f.replace = ""
	if workspace, ok := f.FileSystem.(shellWorkspace); ok {
		return workspace.rename(from, to, overwrite)
	}
	return f.FileSystem.Rename(from, to)
}

func safeLink() command.Command {
	builtin := ln.New()
	return command.Define("ln", func(ctx context.Context, args []string, c *command.Context) command.Result {
		local := *c
		local.FS = linkFS{FileSystem: c.FS}
		return builtin.Execute(ctx, args, &local)
	})
}

type linkFS struct{ bashfs.FileSystem }

func (f linkFS) Remove(name string) error {
	if !runtimePath(bashfs.Clean(absolute(name))) {
		return fs.ErrPermission
	}
	return f.FileSystem.Remove(name)
}
