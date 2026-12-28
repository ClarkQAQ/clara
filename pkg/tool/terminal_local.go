package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"clara/pkg/codemode"
	"clara/pkg/util/errs"
)

const terminalHostArg = "--clara-terminal-host"

// One process owns one PTY. A caller can reconnect from a later Clara process,
// including a connector started after the original websocket has gone away.
// Only the endpoint, the final exit record and the output outlive a host.
type terminalHostRecord struct {
	Address  string
	ExitCode *int
	Accepted map[string]bool
}

type terminalHostResponse struct {
	Foreground        string
	ForegroundUnknown bool
	Error             string
	Accepted          bool
}

func terminalFolder(id string) (string, error) {
	if !strings.HasPrefix(id, "term_") || filepath.Base(id) != id || !filepath.IsLocal(id) {
		return "", errs.New(errs.CodeInvalidArgument, "invalid terminal ID")
	}
	root, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "clara", "terminals", id), nil
}

func refusedTerminalHost(err error) bool {
	if runtime.GOOS == "windows" {
		const wsaeconnrefused = syscall.Errno(10061)
		return errors.Is(err, wsaeconnrefused)
	}
	return errors.Is(err, syscall.ECONNREFUSED)
}

func LocalTerminals(cwd string) TerminalBackend {
	return func(ctx context.Context, r TerminalRequest) (TerminalFrame, error) {
		var frame TerminalFrame
		if r.Op == "detach" {
			return frame, nil
		}
		folder, err := terminalFolder(r.ID)
		if err != nil {
			return frame, err
		}
		if r.Op == "open" {
			if !filepath.IsAbs(r.Cwd) {
				r.Cwd = filepath.Join(cwd, r.Cwd)
			}
			if r.Cwd == "" {
				r.Cwd = "."
			}
			if r.Cwd, err = filepath.Abs(r.Cwd); err != nil {
				return frame, err
			}
			if err = os.MkdirAll(filepath.Dir(folder), 0700); err != nil {
				return frame, err
			}
			if err = os.Mkdir(folder, 0700); err == nil {
				if err = spawnTerminalHost(ctx, r); err != nil {
					if _, statErr := os.Stat(filepath.Join(folder, "host")); os.IsNotExist(statErr) {
						_ = os.RemoveAll(folder)
					}
					return frame, err
				}
				frame.Accepted = true
			} else if !os.IsExist(err) {
				return frame, err
			}
			frame.Cwd = r.Cwd
			r.Op, r.Input = "read", ""
		}
		record, err := loadTerminalHost(folder)
		if os.IsNotExist(err) {
			return frame, nil
		}
		if err != nil {
			return frame, err
		}
		frame.Accepted = frame.Accepted || record.Accepted[r.Key]
		if record.Address != "" {
			reply, callErr := callTerminalHost(ctx, record.Address, r)
			if callErr != nil {
				if ctx.Err() != nil {
					return frame, ctx.Err()
				}
				// The host publishes its final record before closing its listener.
				// A timeout or an interrupted reply can precede context cancellation
				// and says nothing about the PTY that owns this address.
				record, err = loadTerminalHost(folder)
				if err != nil {
					return frame, err
				}
				frame.Accepted = frame.Accepted || record.Accepted[r.Key]
				if r.Op == "send" || r.Op == "resize" {
					return frame, fmt.Errorf("%w: terminal input may have been interrupted: %w", codemode.ErrUncertain, callErr)
				}
				if record.Address != "" && !refusedTerminalHost(callErr) {
					return frame, callErr
				}
			} else {
				if reply.Error != "" {
					return frame, errors.New(reply.Error)
				}
				frame.Accepted = reply.Accepted
				frame.Foreground = reply.Foreground
				frame.ForegroundUnknown = reply.ForegroundUnknown
				frame.Running = true
			}
		} else if r.Op == "send" || r.Op == "resize" {
			return frame, errors.New("terminal has exited")
		}
		if r.Op == "close" {
			return frame, os.RemoveAll(folder)
		}
		frame.ExitCode = record.ExitCode
		history, err := os.Open(filepath.Join(folder, "output"))
		if err != nil {
			return frame, err
		}
		defer history.Close()
		if _, err = history.Seek(r.Offset, io.SeekStart); err != nil {
			return frame, err
		}
		frame.Output, err = io.ReadAll(history)
		return frame, err
	}
}

func loadTerminalHost(dir string) (terminalHostRecord, error) {
	var host terminalHostRecord
	data, err := os.ReadFile(filepath.Join(dir, "host"))
	if err != nil {
		return host, err
	}
	err = json.Unmarshal(data, &host)
	return host, err
}

func (h terminalHostRecord) save(dir string) error {
	data, err := json.Marshal(h)
	if err != nil {
		return err
	}
	file := filepath.Join(dir, "host.new")
	if err = os.WriteFile(file, data, 0600); err != nil {
		return err
	}
	return os.Rename(file, filepath.Join(dir, "host"))
}

func callTerminalHost(ctx context.Context, address string, r TerminalRequest) (terminalHostResponse, error) {
	var result terminalHostResponse
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return result, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err = json.NewEncoder(conn).Encode(r); err != nil {
		return result, err
	}
	err = json.NewDecoder(conn).Decode(&result)
	return result, err
}

func spawnTerminalHost(ctx context.Context, r TerminalRequest) error {
	path, err := os.Executable()
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), path, terminalHostArg)
	detachTerminal(cmd)
	cmd.Stdin = bytes.NewReader(data)
	ready, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	var reply terminalHostResponse
	err = json.NewDecoder(ready).Decode(&reply)
	_ = ready.Close()
	go func() { _ = cmd.Wait() }()
	if err != nil {
		return fmt.Errorf("terminal host startup: %w", err)
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	return nil
}

// RunTerminalHost handles the internal Clara Code subprocess before CLI parsing.
func RunTerminalHost() bool {
	if len(os.Args) != 2 || os.Args[1] != terminalHostArg {
		return false
	}
	var r TerminalRequest
	err := json.NewDecoder(os.Stdin).Decode(&r)
	if err == nil {
		err = runTerminalHost(r)
	}
	if err != nil {
		_ = json.NewEncoder(os.Stdout).Encode(terminalHostResponse{Error: err.Error()})
	}
	return true
}

// Wait for the login banner and prompt to settle before echoing a command.
// Some shells display no prompt, so a silent startup eventually proceeds.
func waitTerminalPrompt(output *os.File) {
	end := time.Now().Add(5 * time.Second)
	var size int64
	var last time.Time
	for time.Now().Before(end) {
		stat, err := output.Stat()
		if err != nil {
			return
		}
		if size != stat.Size() {
			size, last = stat.Size(), time.Now()
		} else if size > 0 && time.Since(last) >= 150*time.Millisecond {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func writeTerminalKeys(input io.Writer, req TerminalRequest) error {
	start := 0
	for _, end := range req.Pauses {
		if end < start || end > len(req.Input) {
			return errors.New("invalid terminal key offset")
		}
		if _, err := io.WriteString(input, req.Input[start:end]); err != nil {
			return err
		}
		// Keep a standalone Escape distinct from an Alt-key chord.
		time.Sleep(100 * time.Millisecond)
		start = end
	}
	_, err := io.WriteString(input, req.Input[start:])
	return err
}

func runTerminalHost(r TerminalRequest) error {
	dir, err := terminalFolder(r.ID)
	if err != nil {
		return err
	}
	output, err := os.OpenFile(filepath.Join(dir, "output"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer output.Close()
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	shell, err := resolveLocalShell()
	if err != nil {
		return err
	}
	input, wait, kill, err := startLocalProcess(context.Background(), shell, Spec{
		Interactive: true, TTY: true, Workdir: r.Cwd, Cols: r.Cols, Rows: r.Rows, Env: map[string]string{"TERM": "xterm-256color"},
	}, output)
	if err != nil {
		return err
	}
	defer input.Close()
	host := terminalHostRecord{Address: listener.Addr().String(), Accepted: map[string]bool{}}
	if r.Input != "" {
		waitTerminalPrompt(output)
		if err = writeTerminalKeys(input, r); err != nil {
			_ = kill()
			return err
		}
	}
	if r.Key != "" {
		host.Accepted[r.Key] = true
	}
	if err = host.save(dir); err != nil {
		_ = kill()
		return err
	}
	_ = json.NewEncoder(os.Stdout).Encode(terminalHostResponse{Accepted: true})
	_ = os.Stdout.Close()
	var mu sync.Mutex
	done := make(chan struct{})
	go func() {
		code, waitErr := wait()
		mu.Lock()
		host.Address = ""
		if waitErr == nil && code >= 0 {
			host.ExitCode = &code
		}
		_ = host.save(dir)
		mu.Unlock()
		_ = listener.Close()
		close(done)
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			<-done
			return nil
		}
		var req TerminalRequest
		err = json.NewDecoder(conn).Decode(&req)
		if err != nil || req.ID != r.ID {
			_ = conn.Close()
			continue
		}
		mu.Lock()
		known := host.Accepted[req.Key]
		mu.Unlock()
		if !known {
			switch req.Op {
			case "send", "resize":
				err = resizeTerminal(input, req.Cols, req.Rows)
				if err == nil && req.Input != "" {
					err = writeTerminalKeys(input, req)
				}
			case "close":
				terminalForeground(input, true)
				err = kill()
				if err == nil {
					<-done
				}
			}
		}
		response := terminalHostResponse{Accepted: known}
		response.Foreground, response.ForegroundUnknown = terminalForeground(input, false)
		if err != nil {
			response.Error = err.Error()
		} else if req.Op == "send" || req.Op == "resize" {
			if req.Key != "" {
				mu.Lock()
				host.Accepted[req.Key] = true
				mu.Unlock()
			}
			response.Accepted = true
		}
		_ = json.NewEncoder(conn).Encode(response)
		_ = conn.Close()
	}
}
