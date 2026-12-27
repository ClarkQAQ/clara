package agentfs

import (
	"context"
	"fmt"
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

type Command struct {
	Script  string `json:"cmd" description:"Shell script. Use regular filesystem paths inside the script."`
	Workdir string `json:"workdir,omitempty" description:"Working directory, defaulting to the active workspace and directory."`
}

type commandPromptData struct {
	Remote, SSH                              bool
	LocalCommandLimit, OutputBytes           int
	LocalTimeout, SSHTimeout, DesktopTimeout time.Duration
	RuntimeDirs                              string
}

func renderCommandDescription(remote, ssh bool, limits runtimesettings.Limits) string {
	return prompts.MustRender("tool-exec_command", commandPromptData{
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

func CommandTool(store *blob.Store, devices *device.Service, account string, cwd func() string, remote bool) tool.Tool {
	return CommandToolInWorkspace(store, devices, account, "", cwd, remote)
}

func CommandToolInWorkspace(store *blob.Store, devices *device.Service, account, root string, cwd func() string, remote bool) tool.Tool {
	return CommandToolWithNamespace(Namespace{Store: store, Account: account, Root: root}, devices, cwd, CommandOptions{Remote: remote, FFmpegEnabled: true})
}

func CommandToolWithNamespace(namespace Namespace, devices *device.Service, cwd func() string, opts CommandOptions) tool.Tool {
	limits := namespace.Store.Limits()
	description := renderCommandDescription(opts.Remote, false, limits)
	timeout := max(limits.LocalCommandTimeout, limits.SSHCommandTimeout, limits.DesktopCommandTimeout) + time.Minute
	commands := opts.localCommands()
	command := tool.Func(tool.Definition{Name: "exec_command", Description: description, Effects: []tool.Effect{tool.EffectExecute}, Timeout: timeout},
		func(ctx context.Context, in Command) (tool.Result, error) {
			workdir := cwd()
			if strings.HasPrefix(workdir, "sftp://") {
				workdir = "ssh://" + strings.TrimPrefix(workdir, "sftp://")
			}
			target, err := ResolveWorkspace(in.Workdir, workdir, namespace.Root)
			if err != nil {
				return tool.Result{}, err
			}
			var env map[string]string
			if zone := timezone(ctx); zone != nil {
				env = map[string]string{"TZ": zone.String()}
			}
			switch target.Scheme {
			case "local":
				ctx, cancel := context.WithTimeout(ctx, limits.LocalCommandTimeout)
				defer cancel()
				return runBash(ctx, namespace, target.Path, in.Script, env, commands, limits.CommandCount)
			case "ssh", "device":
				if !opts.Remote {
					return tool.Result{}, fmt.Errorf("remote commands are unavailable in this workspace")
				}
				spec := tool.Spec{Command: in.Script, Workdir: target.Path, Env: env, Timeout: limits.SSHCommandTimeout, MaxOutput: limits.OutputBytes}
				if target.Scheme == "device" {
					spec.Timeout = limits.DesktopCommandTimeout
					result, err := devices.DesktopCommand(ctx, namespace.Account, target.Alias, spec)
					return desktopCommandResult(ctx, result, err)
				}
				runner, err := devices.Runner(ctx, namespace.Account, target.Alias)
				if err != nil {
					return tool.Result{}, workspaceError(err)
				}
				process, err := runner.Start(ctx, spec)
				if err != nil {
					return tool.Result{}, workspaceError(err)
				}
				defer process.Close()
				var output strings.Builder
				for {
					poll, err := process.Poll(ctx, time.Second)
					output.WriteString(poll.Output)
					if err != nil || !poll.Running {
						return commandResult(output.String(), poll.ExitCode, poll.TimedOut, err)
					}
				}
			default:
				return tool.Result{}, fmt.Errorf("unsupported command workspace")
			}
		})
	if opts.Remote {
		return WorkspaceTool{Tool: command, Devices: devices, SSHDescription: renderCommandDescription(true, true, limits)}
	}
	return command
}

func desktopCommandResult(ctx context.Context, result tool.CommandResult, err error) (tool.Result, error) {
	if errs.IsCode(err, errs.CodeUnsupported) && result.Output == "" {
		return tool.ErrorResult(err.Error()), nil
	}
	if _, ok := apperror.Details(err); !ok {
		return commandResult(result.Output, result.ExitCode, result.TimedOut, err)
	}
	header := err.Error() + "\n"
	out := tool.ErrorResult(header + result.Output)
	out.StatusBytes = len(header)
	// Stop may have canceled the request. Persist the received bytes without
	// reissuing the command or losing the remaining pages.
	if ctx.Err() != nil && core.ToolLimitsFrom(ctx).Store != nil {
		out = core.PageToolResult(context.WithoutCancel(ctx), out)
	}
	return out, nil
}

func commandResult(output string, code int, timedOut bool, err error) (tool.Result, error) {
	if timedOut {
		return tool.ErrorResult("Command timed out. Output may be incomplete.\n" + output), nil
	}
	if err != nil {
		return tool.ErrorResult("Command output may be incomplete: " + err.Error() + "\n" + output), nil
	}
	return tool.TextResult(fmt.Sprintf("Exit %d\n%s", code, output)), nil
}

func runBash(ctx context.Context, namespace Namespace, cwd, script string, env map[string]string, commands []command.Name, commandLimit int) (tool.Result, error) {
	base := BashFS{Context: ctx, Namespace: namespace, versions: new(sync.Map)}
	workspace, err := mountfs.New(mountfs.Options{Base: base})
	if err != nil {
		return tool.Result{}, err
	}
	for _, name := range shellRuntimeDirs {
		if err := workspace.Mount(name, memfs.New()); err != nil {
			return tool.Result{}, err
		}
	}
	stat, err := workspace.Stat(cwd)
	if err != nil || !stat.IsDir() {
		return tool.Result{}, fmt.Errorf("workdir does not exist or is not a directory")
	}
	// The host pages the complete output, so disable go-bash's cumulative output cap.
	outputLimit := 0
	// Let go-bash seed its runtime-only directories without writing its home
	// skeleton into the account workspace.
	if err := workspace.Mount("/home", memfs.New()); err != nil {
		return tool.Result{}, err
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
		return tool.Result{}, err
	}
	if err := workspace.Unmount("/home"); err != nil {
		return tool.Result{}, err
	}
	result, err := runner.Exec(ctx, script, gobash.ExecOptions{Cwd: cwd})
	return commandResult(result.Stdout+result.Stderr, result.ExitCode, ctx.Err() == context.DeadlineExceeded, err)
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
