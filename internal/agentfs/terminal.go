package agentfs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"clara/internal/device"
	gobash "clara/pkg/go-bash"
	"clara/pkg/tool"
	"clara/pkg/util/errs"
	"mvdan.cc/sh/v3/syntax"
)

// TerminalBackend keeps virtual shells separate while routing native windows to
// their original machine, even after the agent changes its working directory.
func TerminalBackend(namespace Namespace, devices *device.Service, cwd func() string, opts CommandOptions) tool.TerminalBackend {
	var mu sync.Mutex
	shells := map[string]*virtualShell{}
	return func(ctx context.Context, req tool.TerminalRequest) (tool.TerminalFrame, error) {
		var frame tool.TerminalFrame
		base := DefaultCwd
		if cwd != nil {
			base = cwd()
		}
		target, err := ResolveWorkspace(req.Cwd, base, namespace.Root)
		if err != nil {
			return frame, err
		}
		if target.Scheme == "sftp" {
			target.Scheme = "ssh"
		}
		if target.Scheme != "local" {
			if !opts.Remote || devices == nil {
				return frame, errs.New(errs.CodeForbidden, "remote terminals are unavailable in this workspace")
			}
			req.Cwd = target.Path
			if target.Scheme == "device" {
				frame, err = devices.DesktopTerminal(ctx, namespace.Account, target.Alias, req)
			} else {
				frame, err = devices.SSHTerminal(ctx, namespace.Account, target.Alias, req)
			}
			frame.Cwd = target.String()
			if errors.Is(err, device.ErrSSHDisabled) {
				return frame, errs.Wrap(errs.CodeForbidden, "SSH terminals disabled", workspaceError(err))
			}
			return frame, workspaceError(err)
		}
		mu.Lock()
		sh := shells[req.ID]
		if req.Op == "close" || req.Op == "detach" {
			delete(shells, req.ID)
			mu.Unlock()
			if sh == nil {
				return frame, nil
			}
			return sh.stop(req)
		}
		if sh == nil {
			sh, err = newVirtualShell(ctx, namespace, opts, target, req)
			if err == nil {
				shells[req.ID] = sh
			}
		}
		mu.Unlock()
		if err != nil {
			return frame, err
		}
		sh.mu.Lock()
		defer sh.mu.Unlock()
		if (req.Op == "open" || req.Op == "send") && req.Input != "" {
			if sh.state.ExitCode != nil {
				return frame, errors.New("virtual terminal has exited")
			}
			sh.state.Interrupted = false
			sh.input(req.Input, true)
		}
		return sh.frame(req)
	}
}

// Only completed commands replace Cwd and Env. Busy records that a new shell
// must report an interruption rather than reissue an unfinished command.
type virtualCheckpoint struct {
	Cwd          string
	Shell        json.RawMessage `json:",omitempty"`
	Line, Script string
	Interrupted  bool
	Env          map[string]string
	Busy         bool
	ExitCode     *int
}

type virtualShell struct {
	live    gobash.ShellState
	mu      sync.Mutex
	state   virtualCheckpoint
	runner  *gobash.Bash
	ctx     context.Context
	cancel  context.CancelFunc
	command *virtualCommand
	line    []rune
	script  string
	output  bytes.Buffer
	offset  int64
}

type virtualCommand struct {
	foreground string
	cancel     context.CancelFunc
	done       chan struct{}
	stdin      *os.File
	sent       chan struct{}
}

func newVirtualShell(ctx context.Context, namespace Namespace, opts CommandOptions, target Target, req tool.TerminalRequest) (*virtualShell, error) {
	sh := &virtualShell{state: virtualCheckpoint{Cwd: target.Path}, offset: req.Offset}
	interrupted := false
	if len(req.State) > 0 {
		if err := json.Unmarshal(req.State, &sh.state); err != nil {
			return nil, err
		}
		if len(sh.state.Shell) > 0 {
			if err := sh.live.Restore(sh.state.Shell); err != nil {
				return nil, err
			}
		}
		interrupted = sh.state.Busy
		if interrupted {
			sh.state.Interrupted = true
		} else {
			sh.line, sh.script = []rune(sh.state.Line), sh.state.Script
		}
		sh.state.Busy = false
	}
	sh.ctx, sh.cancel = context.WithCancel(context.WithoutCancel(ctx))
	seed := map[string]string{}
	if z := timezone(ctx); z != nil {
		seed["TZ"] = z.String()
	}
	runner, err := workspaceBash(sh.ctx, namespace, sh.state.Cwd, seed, opts.localCommands(), namespace.Store.Limits().CommandCount)
	if err != nil {
		sh.cancel()
		return nil, err
	}
	sh.runner = runner
	if interrupted {
		sh.output.WriteString("\r\nCommand interrupted by restart.\r\n")
	}
	if len(req.State) == 0 || interrupted {
		sh.prompt()
	}
	return sh, nil
}

func (sh *virtualShell) stop(req tool.TerminalRequest) (tool.TerminalFrame, error) {
	sh.mu.Lock()
	sh.cancel()
	cmd := sh.command
	if cmd != nil {
		cmd.cancel()
	}
	sh.mu.Unlock()
	if cmd != nil {
		<-cmd.done
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if cmd != nil {
		sh.state.Busy = true
	}
	return sh.frame(req)
}

func (sh *virtualShell) frame(req tool.TerminalRequest) (tool.TerminalFrame, error) {
	if req.Offset < sh.offset || req.Offset > sh.offset+int64(sh.output.Len()) {
		return tool.TerminalFrame{}, errors.New("invalid virtual terminal output cursor")
	}
	sh.output.Next(int(req.Offset - sh.offset))
	sh.offset = req.Offset
	sh.state.Line, sh.state.Script = string(sh.line), sh.script
	var foreground string
	if sh.command != nil {
		foreground = sh.command.foreground
	}
	state, err := json.Marshal(sh.state)
	return tool.TerminalFrame{State: state, Output: bytes.Clone(sh.output.Bytes()), Cwd: (Target{Scheme: "local", Path: sh.state.Cwd}).String(), Running: sh.state.ExitCode == nil, ExitCode: sh.state.ExitCode, Busy: sh.state.Busy, Interrupted: sh.state.Interrupted, Foreground: foreground, ForegroundUnknown: sh.command != nil && foreground == "", Accepted: req.Op == "open" || req.Op == "send"}, err
}

func (sh *virtualShell) prompt() {
	fmt.Fprintf(&sh.output, "%s $ ", sh.state.Cwd)
}

func (sh *virtualShell) Write(p []byte) (int, error) {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	sh.output.Write(bytes.ReplaceAll(p, []byte("\n"), []byte("\r\n")))
	return len(p), nil
}

func (sh *virtualShell) input(text string, echo bool) {
	for _, r := range strings.ReplaceAll(text, "\r\n", "\n") {
		switch r {
		case 3:
			sh.line, sh.script = nil, ""
			sh.output.WriteString("^C\r\n")
			if sh.command != nil {
				sh.command.cancel()
			} else {
				sh.prompt()
			}
		case 4:
			if sh.command != nil {
				sh.command.enqueue("", true)
			} else if len(sh.line) == 0 {
				sh.state.ExitCode = new(int)
				return
			}
		case '\b', 127:
			if len(sh.line) > 0 {
				sh.line = sh.line[:len(sh.line)-1]
				sh.output.WriteString("\b \b")
			}
		case '\r', '\n':
			if echo {
				sh.output.WriteString("\r\n")
			}
			line := string(sh.line) + "\n"
			sh.line = nil
			if sh.command != nil {
				sh.command.enqueue(line, false)
				continue
			}
			sh.script += line
			file, err := syntax.NewParser().Parse(strings.NewReader(sh.script), "")
			if syntax.IsIncomplete(err) {
				sh.output.WriteString("> ")
				continue
			}
			var foreground string
			if err == nil && len(file.Stmts) == 1 {
				if call, ok := file.Stmts[0].Cmd.(*syntax.CallExpr); ok && len(call.Args) > 0 {
					foreground = call.Args[0].Lit()
				}
			}
			sh.start(sh.script, foreground)
			sh.script = ""
		default:
			if echo {
				sh.output.WriteRune(r)
			}
			sh.line = append(sh.line, r)
		}
	}
}

// Pipe input in order without blocking another viewer's interrupt. Bytes left
// unread when a command exits belong to the next prompt (e.g. pasted lines).
func (cmd *virtualCommand) enqueue(line string, eof bool) {
	previous := cmd.sent
	done := make(chan struct{})
	cmd.sent = done
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		if eof {
			_ = cmd.stdin.Close()
		} else {
			_, _ = io.WriteString(cmd.stdin, line)
		}
	}()
}

func (sh *virtualShell) start(script, foreground string) {
	stdin, writer, err := os.Pipe()
	if err != nil {
		fmt.Fprintln(&sh.output, err)
		sh.prompt()
		return
	}
	ctx, cancel := context.WithCancel(sh.ctx)
	cmd := &virtualCommand{foreground: foreground, stdin: writer, cancel: cancel, done: make(chan struct{})}
	sh.command = cmd
	sh.state.Busy = true
	opts := gobash.ExecOptions{ShellState: &sh.live, Cwd: sh.state.Cwd, Env: sh.state.Env, ReplaceEnv: sh.state.Env != nil, RawScript: true, Stdin: stdin, Stdout: sh, Stderr: sh}
	go func() {
		defer close(cmd.done)
		defer cancel()
		defer stdin.Close()
		stop := context.AfterFunc(ctx, func() { _ = writer.Close() })
		result, err := sh.runner.Exec(ctx, script, opts)
		stop()
		sh.mu.Lock()
		defer sh.mu.Unlock()
		cmd.enqueue("", true)
		rest, _ := io.ReadAll(stdin)
		sh.command = nil
		sh.state.Busy = false
		if sh.ctx.Err() != nil {
			return
		}
		if ctx.Err() == nil {
			if result.Cwd != "" {
				snapshot, saveErr := sh.live.Snapshot()
				if saveErr != nil {
					fmt.Fprintf(&sh.output, "Saving shell state: %v\r\n", saveErr)
				} else {
					sh.state.Cwd, sh.state.Env, sh.state.Shell = result.Cwd, result.Env, snapshot
				}
			}
			if err != nil {
				fmt.Fprintf(&sh.output, "%v\r\n", err)
			}
			if result.Exited {
				sh.state.ExitCode = &result.ExitCode
				return
			}
		}
		sh.prompt()
		if len(rest) > 0 && ctx.Err() == nil {
			sh.input(string(rest), false)
		}
	}()
}
