package tool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"clara/pkg/util/errs"
)

// Spec describes one command.
type Spec struct {
	Command     string
	Workdir     string
	Env         map[string]string
	Timeout     time.Duration
	NoTimeout   bool
	MaxOutput   int
	OneShot     bool // Close stdin immediately and collect output until all writers finish.
	TTY         bool
	Interactive bool
	Cols, Rows  int
	onShellExit func()
}

// CommandResult is a completed command.
type CommandResult struct {
	StreamError    string
	Timeout        time.Duration
	Output         string
	ExitCode       int
	TimedOut       bool
	Duration       time.Duration
	ShellExitAfter time.Duration
}

// Poll is one reading of a running command.
type Poll struct {
	OutputOffset   int64
	Output         string
	Running        bool
	ExitCode       int
	TimedOut       bool
	Duration       time.Duration
	ShellExitAfter time.Duration
}

// Process is one running command.
type Process interface {
	Write(context.Context, string) error
	Poll(context.Context, time.Duration) (Poll, error)
	Kill(context.Context) error
	Close() error
}

// Runner starts commands.
type Runner interface {
	Start(context.Context, Spec) (Process, error)
}

// Local runs commands with the host process permissions.
type Local struct{}

// NewLocal creates a local runner.
func NewLocal() *Local { return &Local{} }

// LocalShellName reports the shell selected by the local runner, or an empty name
// when no supported shell is available.
func LocalShellName() string {
	shell, err := resolveLocalShell()
	if err != nil {
		return ""
	}
	return filepath.Base(shell)
}

func (l *Local) Start(ctx context.Context, spec Spec) (Process, error) {
	if !spec.Interactive && strings.TrimSpace(spec.Command) == "" {
		return nil, errs.New(errs.CodeInvalidArgument, "command is empty")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	runCtx, cancel := context.WithCancel(ctx)
	if !spec.NoTimeout {
		cancel()
		runCtx, cancel = context.WithTimeout(ctx, timeout)
	}
	shell, err := resolveLocalShell()
	if err != nil {
		cancel()
		return nil, err
	}
	output := newCapture(spec.MaxOutput)
	if spec.OneShot {
		output.ready = make(chan struct{}, 1)
	}
	started := time.Now()
	var shellExitAfter time.Duration
	if spec.OneShot {
		spec.onShellExit = func() {
			if runCtx.Err() == nil {
				shellExitAfter = time.Since(started)
			}
		}
	}
	stdin, wait, kill, err := startLocalProcess(context.WithoutCancel(runCtx), shell, spec, output)
	if err != nil {
		cancel()
		return nil, err
	}
	if spec.OneShot {
		_ = stdin.Close()
	}
	process := &localProcess{kill: kill, stdin: stdin, output: output, done: make(chan struct{}), started: started, cancel: cancel}
	go func() {
		code, err := wait()
		process.finish(code, err, shellExitAfter)
		close(process.done)
		cancel()
	}()
	go func() {
		select {
		case <-process.done:
		case <-runCtx.Done():
			select {
			case <-process.done:
				return
			default:
			}
			if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				process.markTimedOut()
			}
			if err := process.Kill(context.Background()); err != nil {
				process.mu.Lock()
				process.killErr = err
				process.mu.Unlock()
			}
		}
	}()
	return process, nil
}

func environment(overrides map[string]string) []string {
	env := append([]string(nil), os.Environ()...)
	for key, value := range overrides {
		env = append(env, key+"="+value)
	}
	return env
}

type capture struct {
	ready          chan struct{}
	mu             sync.Mutex
	data           []byte
	read           int
	cap            int
	dropped        int64
	snapshotValid  bool
	snapshotValue  string
	snapshotOffset int64
}

func newCapture(limit int) *capture {
	if limit <= 0 {
		limit = 1 << 20
	}
	return &capture{cap: limit}
}

func (c *capture) Write(data []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.data = append(c.data, data...)
	select {
	case c.ready <- struct{}{}:
	default:
	}
	c.snapshotValid = false
	return len(data), nil
}

func completeUTF8End(data []byte) int {
	end := len(data)
	if end == 0 {
		return 0
	}
	start := end - 1
	for start > 0 && end-start < utf8.UTFMax && !utf8.RuneStart(data[start]) {
		start--
	}
	if !utf8.FullRune(data[start:]) {
		return start
	}
	return end
}

// Only the snapshot has a size limit. A burst must remain readable until
// the consuming poll, including any incomplete UTF-8 sequence at its end.
func (c *capture) drain(finished bool) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.ready:
	default:
	}
	end := len(c.data)
	if !finished {
		end = completeUTF8End(c.data)
	}
	value := string(c.data[c.read:end])
	c.read = end
	if drop := end - c.cap; drop > 0 {
		c.data = c.data[drop:]
		c.dropped += int64(drop)
		c.read -= drop
		if cap(c.data) > 2*len(c.data) {
			c.data = append([]byte(nil), c.data...)
		}
	}
	return value
}

type localProcess struct {
	closeMu  sync.Mutex
	closeErr error
	writeMu  sync.Mutex
	killMu   sync.Mutex
	killSent bool
	kill     func() error
	stdin    interface {
		Write([]byte) (int, error)
		Close() error
	}
	output         *capture
	done           chan struct{}
	started        time.Time
	cancel         context.CancelFunc
	mu             sync.Mutex
	finished       bool
	finishedAt     time.Time
	shellExitAfter time.Duration
	exitCode       int
	timedOut       bool
	waitErr        error
	killErr        error
	closed         bool
}

func (p *localProcess) markTimedOut() {
	p.mu.Lock()
	p.timedOut = true
	p.mu.Unlock()
}

func (p *localProcess) finish(code int, err error, shellExitAfter time.Duration) {
	p.mu.Lock()
	if !p.finished {
		p.finished = true
		p.finishedAt = time.Now()
		p.shellExitAfter = shellExitAfter
		p.waitErr = err
		p.exitCode = code
	}
	p.mu.Unlock()
}

func (p *localProcess) Write(ctx context.Context, input string) error {
	return writeProcessInput(ctx, p.stdin, &p.writeMu, input)
}

func (p *localProcess) Poll(ctx context.Context, wait time.Duration) (Poll, error) {
	if wait <= 0 {
		wait = 5 * time.Second
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	p.mu.Lock()
	finished := p.finished
	p.mu.Unlock()
	if !finished {
		select {
		case <-p.done:
		case <-p.output.ready:
		case <-timer.C:
		case <-ctx.Done():
			return Poll{}, ctx.Err()
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return Poll{
		Output: p.output.drain(p.finished), Running: !p.finished, ExitCode: p.exitCode,
		TimedOut: p.timedOut, ShellExitAfter: p.shellExitAfter, Duration: commandDuration(p.started, p.finishedAt),
	}, errors.Join(p.waitErr, p.killErr)
}

func (p *localProcess) Kill(context.Context) error {
	p.killMu.Lock()
	defer p.killMu.Unlock()
	p.mu.Lock()
	finished := p.finished
	p.mu.Unlock()
	if finished || p.killSent {
		return nil
	}
	err := p.kill()
	if err == nil {
		p.killSent = true
	}
	return err
}

func (p *localProcess) Close() error {
	p.closeMu.Lock()
	defer p.closeMu.Unlock()
	if p.closed {
		return p.closeErr
	}
	p.closed = true
	var err error
	select {
	case <-p.done:
	default:
		err = p.Kill(context.Background())
	}
	p.cancel()
	closeErr := p.stdin.Close()
	if errors.Is(closeErr, os.ErrClosed) {
		closeErr = nil
	}
	if err == nil {
		err = awaitProcessExit(p.done)
	}
	if closeErr != nil {
		closeErr = fmt.Errorf("close command stdin: %w", closeErr)
	}
	p.closeErr = errors.Join(err, closeErr)
	return p.closeErr
}

func awaitProcessExit(done <-chan struct{}) error {
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		return errs.New(errs.CodeInternal, "command did not exit after cancellation")
	}
}

// Commands runs shell commands and manages background processes for the host.
type Commands struct {
	Runner  Runner
	Context context.Context
	// NoDefaultTimeout disables the implicit runtime limit, not explicit timeouts.
	NoDefaultTimeout bool
	// OnChange is called outside registry locks with immutable snapshots.
	OnChange    func(TerminalInfo)
	records     map[string]*terminalRecord
	BufferBytes int

	mu       sync.Mutex
	sessions map[string]Process
	starting int
	closed   bool
}

// NewCommands creates a command host for a runner.
func NewCommands(runner Runner) *Commands {
	return &Commands{Runner: runner, sessions: map[string]Process{}, records: map[string]*terminalRecord{}}
}

// Close stops all running commands.
func (s *Commands) Close() error {
	s.mu.Lock()
	s.closed = true
	sessions := s.sessions
	s.sessions = map[string]Process{}
	s.mu.Unlock()
	var err error
	for id, process := range sessions {
		err = errors.Join(err, s.stopProcess(context.Background(), id, process))
	}
	return err
}

// All returns the model-facing command tools. Background process controls
// belong to the host. Interactive windows are provided by TerminalManager.
func (s *Commands) All() []Tool {
	return []Tool{s.Shell()}
}

type ownedProcess struct {
	Process
	cancel context.CancelFunc
}

func (p *ownedProcess) Close() error {
	defer p.cancel()
	return p.Process.Close()
}

func pollResult(prefix string, poll Poll, err error) Result {
	var builder strings.Builder
	if err != nil {
		fmt.Fprintf(&builder, "Command status unavailable: %v. Output may be incomplete.\n", err)
	} else {
		builder.WriteString(prefix)
		fmt.Fprintf(&builder, "running: %t\n", poll.Running)
		if !poll.Running {
			fmt.Fprintf(&builder, "exit_code: %d\nduration: %s\n", poll.ExitCode, poll.Duration.Round(time.Millisecond))
		}
	}
	if poll.TimedOut {
		builder.WriteString("timed_out: true\n")
	}
	header := builder.Len()
	builder.WriteString(poll.Output)
	result := TextResult(builder.String())
	result.StatusBytes = header
	result.IsError = err != nil || poll.TimedOut || (!poll.Running && poll.ExitCode != 0)
	return result
}

// Cancellation stops waiting; bytes already accepted by stdin cannot be recalled.
// At most one OS write remains in flight per process, and Close releases it.
func writeProcessInput(ctx context.Context, writer io.Writer, mu *sync.Mutex, input string) error {
	for !mu.TryLock() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := ctx.Err(); err != nil {
		mu.Unlock()
		return err
	}
	done := make(chan error, 1)
	go func() { defer mu.Unlock(); _, err := io.WriteString(writer, input); done <- err }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		return err
	}
}

func terminalRows(spec Spec) int {
	if spec.Rows > 0 {
		return spec.Rows
	}
	return 24
}
func terminalCols(spec Spec) int {
	if spec.Cols > 0 {
		return spec.Cols
	}
	return 80
}

func (p *localProcess) Resize(cols, rows int) error { return resizeTerminal(p.stdin, cols, rows) }
