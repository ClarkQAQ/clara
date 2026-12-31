package shell

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"clara/pkg/core"
	"clara/pkg/util/errs"
	"clara/pkg/util/process"
	"clara/pkg/util/sshclient"
	"golang.org/x/crypto/ssh"
)

// SSHConfig configures an SSH command runner.
type SSHConfig struct {
	Address         string
	User            string
	Password        string
	PrivateKey      []byte
	HostKeyCallback ssh.HostKeyCallback
	AllowInsecure   bool
	Timeout         time.Duration
	// DialContext opens the transport for the configured address. Nil dials TCP directly.
	// The runner closes the returned connection.
	DialContext func(context.Context, string, string) (net.Conn, error)
}

// SSH starts commands on a remote host.
type SSH struct {
	config SSHConfig
}

// NewSSH creates an SSH runner.
func NewSSH(config SSHConfig) (*SSH, error) {
	if config.Address == "" || config.User == "" {
		return nil, errs.New(errs.CodeInvalidArgument, "SSH address and user are required")
	}
	if config.HostKeyCallback == nil {
		if !config.AllowInsecure {
			return nil, errs.New(errs.CodeForbidden, "SSH host-key callback is required")
		}
		config.HostKeyCallback = ssh.InsecureIgnoreHostKey()
	}
	return &SSH{config: config}, nil
}

func (s *SSH) Start(ctx context.Context, spec Spec) (Process, error) {
	command, err := sshCommand(spec)
	if err != nil {
		return nil, err
	}
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = core.ToolLimitsFrom(ctx).Timeout
	}
	auth, err := sshclient.AuthMethods(s.config.PrivateKey, s.config.Password)
	if err != nil {
		return nil, err
	}
	if len(auth) == 0 {
		return nil, errs.New(errs.CodeUnauthorized, "SSH requires a password or private key")
	}
	config := &ssh.ClientConfig{
		User: s.config.User, Auth: auth, HostKeyCallback: s.config.HostKeyCallback,
		Timeout: s.config.Timeout,
	}
	process, err := sshclient.Open(ctx, s.config.Address, s.config.DialContext, config, func(client *ssh.Client) (*sshProcess, error) {
		return startSSHProcess(client, spec, command)
	})
	if err != nil {
		return nil, err
	}
	runCtx, cancelRun := context.WithCancel(ctx)
	if !spec.NoTimeout {
		cancelRun()
		runCtx, cancelRun = context.WithTimeout(ctx, timeout)
	}
	process.cancel = cancelRun
	go func() { process.finish(process.session.Wait()); close(process.done); cancelRun() }()
	go process.watch(runCtx, func() { _ = process.client.Close() })
	return process, nil
}

func startSSHProcess(client *ssh.Client, spec Spec, command string) (*sshProcess, error) {
	session, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	if spec.TTY {
		cols, rows := process.TerminalSize(spec.Cols, spec.Rows)
		if err := session.RequestPty("xterm", rows, cols, ssh.TerminalModes{}); err != nil {
			return nil, err
		}
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		return nil, err
	}
	output := newCapture(spec.MaxOutput)
	if spec.OneShot {
		output.ready = make(chan struct{}, 1)
	}
	session.Stdout = output
	session.Stderr = output
	started := time.Now()
	if err := session.Start(command); err != nil {
		return nil, err
	}
	if spec.OneShot {
		_ = stdin.Close()
	}
	return &sshProcess{
		session: session, client: client,
		processIO: processIO{stdin: stdin, output: output, done: make(chan struct{}), started: started},
	}, nil
}

var sshEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// SSH exec carries a single command string. Encode metadata as shell words
// and leave the requested script in the remote shell's own syntax.
func sshCommand(spec Spec) (string, error) {
	if strings.TrimSpace(spec.Command) == "" {
		return "", errs.New(errs.CodeInvalidArgument, "command is empty")
	}
	if strings.ContainsRune(spec.Command, 0) || strings.ContainsRune(spec.Workdir, 0) {
		return "", errs.New(errs.CodeInvalidArgument, "SSH command and working directory must not contain NUL bytes")
	}
	if spec.Workdir == "" && len(spec.Env) == 0 {
		return spec.Command, nil
	}

	var command strings.Builder
	if spec.Workdir != "" {
		command.WriteString("cd ")
		// An explicit relative path bypasses CDPATH and cd's special "-" operand.
		prefix := "./"
		if strings.HasPrefix(spec.Workdir, "/") {
			prefix = ""
		}
		WriteQuotedWord(&command, prefix, spec.Workdir)
		command.WriteString(" || exit\n")
	}
	if len(spec.Env) > 0 {
		command.WriteString("export")
		for _, name := range slices.Sorted(maps.Keys(spec.Env)) {
			if !sshEnvName.MatchString(name) {
				return "", errs.New(errs.CodeInvalidArgument, fmt.Sprintf("invalid SSH environment variable name %q", name))
			}
			value := spec.Env[name]
			if strings.ContainsRune(value, 0) {
				return "", errs.New(errs.CodeInvalidArgument, fmt.Sprintf("SSH environment variable %q contains a NUL byte", name))
			}
			command.WriteByte(' ')
			WriteQuotedWord(&command, name, "=", value)
		}
		command.WriteString(" || exit\n")
	}
	command.WriteString(spec.Command)
	return command.String(), nil
}

func WriteQuotedWord(command *strings.Builder, parts ...string) {
	command.WriteByte('\'')
	for _, part := range parts {
		command.WriteString(strings.ReplaceAll(part, "'", "'\\''"))
	}
	command.WriteByte('\'')
}

type sshProcess struct {
	processIO
	closeMu  sync.Mutex
	closeErr error
	session  *ssh.Session
	client   *ssh.Client
	cancel   context.CancelFunc
	closed   bool
}

func (p *sshProcess) finish(err error) {
	p.mu.Lock()
	if !p.finished {
		p.finished = true
		p.finishedAt = time.Now()
		p.waitErr = err
		if exit, ok := errors.AsType[*ssh.ExitError](err); ok {
			p.exitCode = exit.ExitStatus()
			p.waitErr = nil
		}
	}
	p.mu.Unlock()
}

func (p *sshProcess) Poll(ctx context.Context, wait time.Duration) (Poll, error) {
	if err := p.waitReady(ctx, wait); err != nil {
		return Poll{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	waitErr := p.waitErr
	if p.timedOut {
		waitErr = nil
	}
	return Poll{
		Output: p.output.drain(p.finished), Running: !p.finished, ExitCode: p.exitCode,
		TimedOut: p.timedOut, Duration: commandDuration(p.started, p.finishedAt),
	}, waitErr
}

func (p *sshProcess) Kill(context.Context) error {
	return errors.Join(p.session.Signal(ssh.SIGKILL), p.session.Close())
}

func (p *sshProcess) Close() error {
	p.closeMu.Lock()
	defer p.closeMu.Unlock()
	if p.closed {
		return p.closeErr
	}
	p.closed = true
	p.cancel()
	err := p.client.Close()
	if errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) {
		err = nil
	}
	p.closeErr = errors.Join(err, awaitProcessExit(p.done))
	return p.closeErr
}

func (p *sshProcess) Resize(cols, rows int) error { return p.session.WindowChange(rows, cols) }
