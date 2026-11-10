package agentfs

import (
	"context"
	"fmt"
	"strings"
	"time"

	"clara-cloud/internal/blob"
	"clara-cloud/internal/device"
	"clara-code/pkg/tool"
	gobash "github.com/mark3labs/go-bash"
	"github.com/mark3labs/go-bash/fs/memfs"
	"github.com/mark3labs/go-bash/fs/mountfs"
)

const LocalShellInstructions = "Local commands run in go-bash, an in-process Bash sandbox with built-in commands and network access disabled. Use command -v to check availability. The account workspace is shared with file tools and persists across calls. The Shell mounts /tmp, /proc, /dev, /etc, /bin, and /usr in memory for each command call; these mounts are separate from the persistent workspace."

var shellRuntimeDirs = [...]string{"/tmp", "/proc", "/dev", "/etc", "/bin", "/usr"}

type Command struct {
	Script  string `json:"cmd"`
	Workdir string `json:"workdir,omitempty"`
}

func CommandTool(store *blob.Store, devices *device.Service, account string, cwd func() string, remote bool) tool.Tool {
	description := "Run a shell script. Use local:/// for the account workspace. " + LocalShellInstructions
	if remote {
		description += " Use ssh://DEVICE/path to run a script in the authorized device's shell."
	}
	return tool.Func(tool.Definition{Name: "exec_command", Description: description, Effects: []tool.Effect{tool.EffectExecute}, Timeout: 5 * time.Minute},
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
				return runBash(ctx, store, account, target.Path, in.Script)
			case "ssh":
				if !remote {
					return tool.Result{}, fmt.Errorf("remote commands require the account's Clara")
				}
				runner, err := devices.Runner(ctx, account, target.Alias)
				if err != nil {
					return tool.Result{}, err
				}
				process, err := runner.Start(ctx, tool.Spec{Command: in.Script, Workdir: target.Path, Timeout: 4 * time.Minute, MaxOutput: 65536})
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
					if len(output) < 65536 {
						output += poll.Output[:min(len(poll.Output), 65536-len(output))]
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

func runBash(ctx context.Context, store *blob.Store, account, cwd, script string) (tool.Result, error) {
	base := BashFS{Context: ctx, Store: store, Account: account}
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
	outputLimit, commandLimit := 65536, 5000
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
