package node

import (
	"clara/pkg/tool/shell"
	"clara/pkg/tool/terminal"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ClarkQAQ/podkit"
)

func shellEnv(base, override map[string]string) map[string]string {
	if base == nil {
		return maps.Clone(override)
	}
	env := maps.Clone(base)
	maps.Copy(env, override)
	return env
}

func (i *instance) shell(ctx context.Context, s shell.Spec, q Request) (Reply, error) {
	i.mu.Lock()
	if err := i.authorize(q, true); err != nil {
		i.mu.Unlock()
		return Reply{}, err
	}
	i.busy++
	cmd := i.command
	cmd.Path = "/bin/sh"
	cmd.Dir = s.Workdir
	cmd.Args = []string{"-c", s.Command}
	cmd.MergeStderr = true
	cmd.Env = shellEnv(cmd.Env, s.Env)
	vm := i.vm
	i.mu.Unlock()
	defer i.finish()
	if s.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.Timeout)
		defer cancel()
	}
	start := time.Now()
	p, err := vm.Spawn(ctx, cmd)
	if err != nil {
		return Reply{}, err
	}
	p.Stdin.Close()
	stop := context.AfterFunc(ctx, func() { _ = p.KillTree() })
	defer stop()
	var data strings.Builder
	_, readErr := io.Copy(&data, p.Stdout)
	exit, err := p.Wait()
	result := shell.CommandResult{Output: data.String(), Duration: time.Since(start), ExitCode: exit.ExitCode, TimedOut: errors.Is(ctx.Err(), context.DeadlineExceeded), Timeout: s.Timeout}
	if readErr != nil {
		result.StreamError = readErr.Error()
	}
	return Reply{Shell: &result}, err
}

// Allow a foreground client to miss heartbeat polls without keeping a
// disconnected PTY attached for the lifetime of the container.
const terminalLease = 90 * time.Second

type window struct {
	p         *podkit.Process
	path      string
	exit      *int
	connected bool
	until     time.Time
	stopped   chan struct{}
	pending   []chan struct{}
	accepted  map[string]error
}

func (i *instance) hasTerminal(now time.Time) bool {
	active := false
	for _, w := range i.windows {
		if !w.connected || w.exit != nil {
			continue
		}
		if w.until.IsZero() {
			w.until = now.Add(terminalLease)
		}
		if now.Before(w.until) {
			active = true
			continue
		}
		w.connected = false
		if i.lastIdle.Before(w.until) {
			i.lastIdle = w.until
		}
	}
	return active
}

// Input turns are assigned while holding the instance lock. Waiting on a
// previous request, pacing keystrokes and writing to the PTY never hold it.
func (i *instance) sendInput(ctx context.Context, w *window, r terminal.Request, q Request) (err error) {
	written := 0
	turn := make(chan struct{})
	w.pending = append(w.pending, turn)
	defer func() {
		if err != nil && r.Key != "" && written > 0 {
			// A retry must not resend the prefix that reached the guest.
			w.accepted[r.Key] = err
		}
		pos := slices.Index(w.pending, turn)
		w.pending = slices.Delete(w.pending, pos, pos+1)
		if pos == 0 && len(w.pending) > 0 {
			close(w.pending[0])
		}
	}()
	if len(w.pending) > 1 {
		i.mu.Unlock()
		select {
		case <-turn:
		case <-ctx.Done():
			err = ctx.Err()
		case <-w.stopped:
			err = io.ErrClosedPipe
		}
		i.mu.Lock()
		if err != nil {
			return err
		}
	}
	if i.windows[r.ID] != w {
		return io.ErrClosedPipe
	}
	if result, known := w.accepted[r.Key]; known {
		return result
	}
	start := 0
	for step := 0; step <= len(r.Pauses); step++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := i.authorize(q, true); err != nil {
			return err
		}
		end := len(r.Input)
		pause := step < len(r.Pauses)
		if pause {
			end = r.Pauses[step]
		}
		i.mu.Unlock()
		if end > start {
			var n int
			n, err = io.WriteString(w.p.Stdin, r.Input[start:end])
			written += n
			if err == nil && n != end-start {
				err = io.ErrShortWrite
			}
		}
		if err == nil && pause {
			select {
			case <-time.After(100 * time.Millisecond):
			case <-ctx.Done():
				err = ctx.Err()
			case <-w.stopped:
				err = io.ErrClosedPipe
			}
		}
		i.mu.Lock()
		if err != nil {
			return err
		}
		if i.windows[r.ID] != w {
			return io.ErrClosedPipe
		}
		start = end
	}
	return nil
}

// Page by byte offset. The complete stream stays on disk.
func readChunk(name string, offset int64) ([]byte, int64, error) {
	if offset < 0 {
		return nil, offset, fs.ErrInvalid
	}
	f, err := os.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, offset, nil
	}
	if err != nil {
		return nil, offset, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.NewSectionReader(f, offset, 64<<10))
	return data, offset + int64(len(data)), err
}

func (i *instance) terminal(ctx context.Context, r terminal.Request, q Request) (Reply, error) {
	i.mu.Lock()
	out, err := i.terminalLocked(ctx, r, q)
	w := i.windows[r.ID]
	i.mu.Unlock()
	if err == nil && w != nil {
		out.Terminal.Output, _, err = readChunk(w.path, r.Offset)
	}
	return out, err
}

func (i *instance) terminalLocked(ctx context.Context, r terminal.Request, q Request) (Reply, error) {
	frame := &terminal.Frame{Cwd: r.Cwd}
	out := Reply{Terminal: frame}
	if !validID(r.ID) {
		return out, fs.ErrInvalid
	}
	start := 0
	for _, end := range r.Pauses {
		if end < start || end > len(r.Input) {
			return out, fs.ErrInvalid
		}
		start = end
	}
	w := i.windows[r.ID]
	if w == nil && (r.Op == "close" || r.Op == "detach" || r.Op == "read") {
		return out, nil
	}
	if err := i.authorize(q, true); err != nil {
		return out, err
	}
	if w == nil {
		if r.Op != "open" {
			return out, fs.ErrNotExist
		}
		cmd := i.command
		cmd.Path = "/bin/sh"
		cmd.Dir = r.Cwd
		cmd.Args = []string{"-i"}
		cmd.PTY = true
		cmd.Term = "xterm-256color"
		cmd.Cols = uint16(r.Cols)
		cmd.Rows = uint16(r.Rows)
		cmd.MergeStderr = true
		file, err := os.CreateTemp(i.worker.home.Path("logs"), i.c.ID+"-terminal-*")
		if err != nil {
			return out, err
		}
		proc, err := i.vm.Spawn(i.worker.ctx, cmd)
		if err != nil {
			file.Close()
			os.Remove(file.Name())
			return out, err
		}
		w = &window{p: proc, path: file.Name(), accepted: map[string]error{}, stopped: make(chan struct{})}
		i.windows[r.ID] = w
		go func() {
			_, _ = io.Copy(file, proc.Stdout)
			file.Close()
			exit, _ := proc.Wait()
			close(w.stopped)
			i.mu.Lock()
			defer i.mu.Unlock()
			w.exit = &exit.ExitCode
			if i.windows[r.ID] == w {
				i.lastIdle = time.Now()
			} else {
				os.Remove(w.path)
			}
		}()
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if !r.Background && w.exit == nil {
		switch r.Op {
		case "read", "open", "send", "write", "resize":
			w.connected = true
			w.until = time.Now().Add(terminalLease)
		}
	}
	if result, known := w.accepted[r.Key]; known {
		if result != nil {
			return out, result
		}
	} else {
		switch r.Op {
		case "close":
			if w.exit == nil {
				_ = w.p.KillTree()
			}
			delete(i.windows, r.ID)
			os.Remove(w.path)
			i.lastIdle = time.Now()
			frame.Accepted = true
			return out, nil
		case "detach":
			w.connected = false
			i.lastIdle = time.Now()
		case "resize":
			if err := w.p.Resize(uint16(r.Cols), uint16(r.Rows)); err != nil {
				return out, err
			}
		case "open", "send", "write":
			if err := i.sendInput(ctx, w, r, q); err != nil {
				return out, err
			}
		case "read":
		default:
			return out, fs.ErrInvalid
		}
		if r.Key != "" && r.Op != "read" {
			w.accepted[r.Key] = nil
		}
	}
	frame.Accepted = true
	frame.Running = w.exit == nil
	frame.ExitCode = w.exit
	frame.ForegroundUnknown = true
	return out, nil
}
