package agentfs

import (
	"context"
	"fmt"
	"strings"
	"time"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/device"
	"clara-code/pkg/tool"
	gobash "github.com/mark3labs/go-bash"
	"github.com/mark3labs/go-bash/fs/memfs"
	"github.com/mark3labs/go-bash/fs/mountfs"
)

const (
	commandTimeout       = 5 * time.Minute
	remoteCommandTimeout = 4 * time.Minute
	commandOutputLimit   = 64 << 10
	localCommandLimit    = 5000
)

var shellRuntimeDirs = [...]string{"/tmp", "/proc", "/dev", "/etc", "/bin", "/usr"}

var (
	localCommandDescription  = renderCommandDescription(false)
	remoteCommandDescription = renderCommandDescription(true)
)

type Command struct {
	Script  string `json:"cmd" description:"Shell script. Use regular filesystem paths inside the script."`
	Workdir string `json:"workdir,omitempty" description:"Working directory, defaulting to the active workspace and directory."`
}

type commandPromptData struct {
	Remote                       bool
	LocalCommandLimit, OutputKiB int
	LocalMinutes, RemoteMinutes  int
	RuntimeDirs                  string
}

func renderCommandDescription(remote bool) string {
	return prompts.MustRender("tool-exec_command", commandPromptData{
		Remote: remote, LocalCommandLimit: localCommandLimit, OutputKiB: commandOutputLimit >> 10,
		LocalMinutes: int(commandTimeout / time.Minute), RemoteMinutes: int(remoteCommandTimeout / time.Minute),
		RuntimeDirs: strings.Join(shellRuntimeDirs[:], ", "),
	})
}

func CommandTool(store *blob.Store, devices *device.Service, account string, cwd func() string, remote bool) tool.Tool {
	return CommandToolInWorkspace(store, devices, account, "", cwd, remote)
}

func CommandToolInWorkspace(store *blob.Store, devices *device.Service, account, root string, cwd func() string, remote bool) tool.Tool {
	description := localCommandDescription
	if remote {
		description = remoteCommandDescription
	}
	return tool.Func(tool.Definition{Name: "exec_command", Description: description, Effects: []tool.Effect{tool.EffectExecute}, Timeout: commandTimeout},
		func(ctx context.Context, in Command) (tool.Result, error) {
			workdir := cwd()
			if strings.HasPrefix(workdir, "sftp://") {
				workdir = "ssh://" + strings.TrimPrefix(workdir, "sftp://")
			}
			target, err := Resolve(in.Workdir, workdir)
			if err != nil {
				return tool.Result{}, err
			}
			switch target.Scheme {
			case "local":
				if name, ok := WorkspaceName(root, target.Path); ok {
					target.Path = name
				}
				return runBash(ctx, store, account, root, target.Path, in.Script)
			case "ssh":
				if !remote {
					return tool.Result{}, fmt.Errorf("remote commands require the account's Clara")
				}
				runner, err := devices.Runner(ctx, account, target.Alias)
				if err != nil {
					return tool.Result{}, err
				}
				process, err := runner.Start(ctx, tool.Spec{Command: in.Script, Workdir: target.Path, Timeout: remoteCommandTimeout, MaxOutput: commandOutputLimit})
				if err != nil {
					return tool.Result{}, err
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
				return tool.Result{}, fmt.Errorf("use ssh:// for remote commands")
			}
		})
}

func runBash(ctx context.Context, store *blob.Store, account, root, cwd, script string) (tool.Result, error) {
	base := BashFS{Context: ctx, Store: store, Account: account, Root: root}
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
	runner, err := gobash.New(gobash.BashOptions{FS: workspace,
		Env:             map[string]string{"HOME": "/", "PATH": "/bin:/usr/bin"},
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
