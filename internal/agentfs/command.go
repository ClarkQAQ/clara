package agentfs

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"clara/internal/agent/prompts"
	"clara/internal/blob"
	"clara/internal/device"
	gobash "clara/pkg/go-bash"
	"clara/pkg/go-bash/builtins/ln"
	"clara/pkg/go-bash/builtins/mv"
	"clara/pkg/go-bash/command"
	bashfs "clara/pkg/go-bash/fs"
	"clara/pkg/go-bash/fs/memfs"
	"clara/pkg/go-bash/fs/mountfs"
	"clara/pkg/model"
	"clara/pkg/tool"
)

const (
	commandTimeout       = 5 * time.Minute
	remoteCommandTimeout = 4 * time.Minute
	commandOutputLimit   = 64 << 10
	localCommandLimit    = 5000
)

var shellRuntimeDirs = [...]string{"/tmp", "/proc", "/dev", "/etc", "/bin", "/usr"}

var (
	localCommandDescription  = renderCommandDescription(false, false)
	remoteCommandDescription = renderCommandDescription(true, false)
	sshCommandDescription    = renderCommandDescription(true, true)
)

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
	Remote, SSH                  bool
	LocalCommandLimit, OutputKiB int
	LocalMinutes, RemoteMinutes  int
	RuntimeDirs                  string
}

func renderCommandDescription(remote, ssh bool) string {
	return prompts.MustRender("tool-exec_command", commandPromptData{
		Remote: remote, SSH: ssh, LocalCommandLimit: localCommandLimit, OutputKiB: commandOutputLimit >> 10,
		LocalMinutes: int(commandTimeout / time.Minute), RemoteMinutes: int(remoteCommandTimeout / time.Minute),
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
	description := localCommandDescription
	if opts.Remote {
		description = remoteCommandDescription
	}
	commands := opts.localCommands()
	command := tool.Func(tool.Definition{Name: "exec_command", Description: description, Effects: []tool.Effect{tool.EffectExecute}, Timeout: commandTimeout},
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
				return runBash(ctx, namespace, target.Path, in.Script, env, commands)
			case "ssh", "device":
				if !opts.Remote {
					return tool.Result{}, fmt.Errorf("remote commands are unavailable in this workspace")
				}
				spec := tool.Spec{Command: in.Script, Workdir: target.Path, Env: env, Timeout: remoteCommandTimeout, MaxOutput: commandOutputLimit}
				if target.Scheme == "device" {
					result, err := devices.DesktopCommand(ctx, namespace.Account, target.Alias, spec)
					if err != nil {
						return tool.Result{}, err
					}
					if result.TimedOut {
						return tool.TextResult("Command timed out\n" + result.Output), nil
					}
					return tool.TextResult(fmt.Sprintf("Exit %d\n%s", result.ExitCode, result.Output)), nil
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
				var output string
				for {
					poll, err := process.Poll(ctx, time.Second)
					if err != nil {
						return tool.Result{}, err
					}
					if len(output) < commandOutputLimit {
						output += poll.Output[:min(len(poll.Output), commandOutputLimit-len(output))]
					}
					if !poll.Running {
						return tool.TextResult(fmt.Sprintf("Exit %d\n%s", poll.ExitCode, output)), nil
					}
				}
			default:
				return tool.Result{}, fmt.Errorf("unsupported command workspace")
			}
		})
	if opts.Remote {
		return WorkspaceTool{Tool: command, Devices: devices, SSHDescription: sshCommandDescription}
	}
	return command
}

func runBash(ctx context.Context, namespace Namespace, cwd, script string, env map[string]string, commands []command.Name) (tool.Result, error) {
	base := BashFS{Context: ctx, Namespace: namespace}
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
	outputLimit, commandLimit := commandOutputLimit, localCommandLimit
	// Let go-bash seed its runtime-only directories without writing its home
	// skeleton into the account workspace.
	if err := workspace.Mount("/home", memfs.New()); err != nil {
		return tool.Result{}, err
	}
	shellEnv := map[string]string{"HOME": SpaceRoot, "PATH": "/bin:/usr/bin"}
	for name, value := range env {
		shellEnv[name] = value
	}
	runner, err := gobash.New(gobash.BashOptions{FS: shellWorkspace{FileSystem: workspace, namespace: base.Namespace, ctx: ctx},
		Env:             shellEnv,
		Commands:        commands,
		CustomCommands:  []command.Command{safeMove(), safeLink()},
		ExecutionLimits: &gobash.ExecutionLimits{MaxOutputSize: &outputLimit, MaxCommandCount: &commandLimit}})
	if err != nil {
		return tool.Result{}, err
	}
	if err := workspace.Unmount("/home"); err != nil {
		return tool.Result{}, err
	}
	result, err := runner.Exec(ctx, script, gobash.ExecOptions{Cwd: cwd})
	if err != nil {
		return tool.Result{}, err
	}
	return tool.TextResult(fmt.Sprintf("Exit %d\n%s%s", result.ExitCode, result.Stdout, result.Stderr)), nil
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
