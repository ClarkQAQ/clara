package device

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/tool/fs/sftp"
	"golang.org/x/crypto/ssh"
)

const sshTimeout = 10 * time.Second

type connectionError struct {
	stage string
	alias string
	err   error
}

func (e *connectionError) Error() string {
	return fmt.Sprintf("%s (%s): %v", e.stage, e.alias, e.err)
}

func (e *connectionError) Unwrap() error { return e.err }

func failureDetails(err error) (stage, alias string) {
	var staged *connectionError
	if errors.As(err, &staged) {
		return staged.stage, staged.alias
	}
	return "configuration", ""
}

func (s *Service) Runner(ctx context.Context, account, alias string) (tool.Runner, error) {
	access := s.sshContext()
	route, err := s.target(ctx, account, alias)
	if err != nil {
		return nil, err
	}
	return deviceRunner{access: access, route: route}, nil
}

type deviceRunner struct {
	access context.Context
	route  []endpoint
}

func (r deviceRunner) Start(ctx context.Context, spec tool.Spec) (tool.Process, error) {
	ctx, release, err := beginSSH(ctx, r.access)
	if err != nil {
		return nil, err
	}
	runner, err := r.ssh(ctx)
	if err != nil {
		release()
		return nil, err
	}
	process, err := runner.Start(ctx, spec)
	if err != nil {
		release()
		return nil, err
	}
	return &deviceProcess{Process: process, release: release}, nil
}

type deviceProcess struct {
	tool.Process
	release context.CancelFunc
}

func (p *deviceProcess) Close() error {
	p.release()
	return p.Process.Close()
}

func (s *Service) Files(ctx context.Context, account, alias string) (corefs.FS, func() error, error) {
	ctx, release, err := beginSSH(ctx, s.sshContext())
	if err != nil {
		return nil, nil, err
	}
	route, err := s.target(ctx, account, alias)
	if err != nil {
		release()
		return nil, nil, err
	}
	remote, close, err := files(ctx, route)
	if err != nil {
		release()
		return nil, nil, err
	}
	return remote, func() error {
		defer release()
		return close()
	}, nil
}

func files(ctx context.Context, route []endpoint) (corefs.FS, func() error, error) {
	host := route[len(route)-1]
	remote, err := sftp.Dial(ctx, sftp.Config{
		Address: host.Address, User: host.Username, PrivateKey: host.PrivateKey, Root: "/",
		HostKeyCallback: host.hostKeyCallback(ctx), Timeout: sshTimeout, DialContext: routeDialer(route),
	})
	if err != nil {
		var staged *connectionError
		switch {
		case errors.As(err, &staged):
			return nil, nil, err
		case errors.Is(err, sftp.ErrSSHHandshake):
			return nil, nil, &connectionError{stage: "target-auth", alias: host.Alias, err: err}
		default:
			return nil, nil, &connectionError{stage: "sftp", alias: host.Alias, err: err}
		}
	}
	stop := context.AfterFunc(ctx, func() { _ = remote.Close() })
	return remote, func() error {
		stop()
		return remote.Close()
	}, nil
}

func routeDialer(route []endpoint) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, _ string) (net.Conn, error) {
		var upstream jumpClient
		for _, hop := range route[:len(route)-1] {
			connection, err := upstream.dial(ctx, network, hop, "jump-auth")
			if err != nil {
				return nil, err
			}
			client, err := openJump(ctx, connection, hop)
			if err != nil {
				return nil, &connectionError{stage: "jump-auth", alias: hop.Alias, err: err}
			}
			upstream = jumpClient{client: client, alias: hop.Alias}
		}
		return upstream.dial(ctx, network, route[len(route)-1], "target-auth")
	}
}

type jumpClient struct {
	client *ssh.Client
	alias  string
}

func (j jumpClient) dial(ctx context.Context, network string, host endpoint, authStage string) (net.Conn, error) {
	if j.client == nil {
		connection, err := (&net.Dialer{}).DialContext(ctx, network, host.Address)
		if err != nil {
			return nil, &connectionError{stage: authStage, alias: host.Alias, err: err}
		}
		return connection, nil
	}
	connection, err := j.client.DialContext(ctx, network, host.Address)
	if err != nil {
		_ = j.client.Close()
		return nil, &connectionError{stage: "forward", alias: j.alias, err: err}
	}
	return &jumpConnection{Conn: connection, jump: j.client}, nil
}

func openJump(ctx context.Context, connection net.Conn, host endpoint) (*ssh.Client, error) {
	signer, err := ssh.ParsePrivateKey(host.PrivateKey)
	if err != nil {
		_ = connection.Close()
		return nil, errors.New("invalid SSH identity")
	}
	stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stop()
	client, channels, requests, err := ssh.NewClientConn(connection, host.Address, &ssh.ClientConfig{
		User: host.Username, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: host.hostKeyCallback(ctx),
	})
	if err != nil {
		_ = connection.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if !stop() {
		_ = client.Close()
		return nil, ctx.Err()
	}
	return ssh.NewClient(client, channels, requests), nil
}

func (host endpoint) hostKeyCallback(ctx context.Context) ssh.HostKeyCallback {
	fingerprint := host.Fingerprint
	deadline := time.Now().Add(sshTimeout)
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		observed := ssh.FingerprintSHA256(key)
		if fingerprint != "" {
			return checkHostFingerprint(fingerprint, observed)
		}
		learnCtx, cancel := context.WithDeadline(ctx, deadline)
		defer cancel()
		if err := host.RememberHost(learnCtx, observed); err != nil {
			return err
		}
		// Rekeying continues to verify the accepted key after the dial context expires.
		fingerprint = observed
		return nil
	}
}

func checkHostFingerprint(expected, observed string) error {
	if expected != observed {
		return errors.New("SSH host key does not match the trusted fingerprint")
	}
	return nil
}

// Closing the jump socket also interrupts a forwarded channel stalled during shutdown.
type jumpConnection struct {
	net.Conn
	jump      *ssh.Client
	closeOnce sync.Once
	closeErr  error
}

func (c *jumpConnection) Close() error {
	c.closeOnce.Do(func() { c.closeErr = c.jump.Close() })
	return c.closeErr
}

func (r deviceRunner) ssh(ctx context.Context) (*tool.SSH, error) {
	host := r.route[len(r.route)-1]
	return tool.NewSSH(tool.SSHConfig{
		Address: host.Address, User: host.Username, PrivateKey: host.PrivateKey,
		HostKeyCallback: host.hostKeyCallback(ctx), Timeout: sshTimeout, DialContext: routeDialer(r.route),
	})
}

func (s *Service) SSHTerminal(ctx context.Context, account, alias string, req tool.TerminalRequest) (tool.TerminalFrame, error) {
	var frame tool.TerminalFrame
	if req.Op == "detach" {
		return frame, nil
	}
	runner, err := s.Runner(ctx, account, alias)
	if err != nil {
		return frame, err
	}
	route := runner.(deviceRunner)
	ctx, release, err := beginSSH(ctx, route.access)
	if err != nil {
		return frame, err
	}
	defer release()
	ssh, err := route.ssh(ctx)
	if err != nil {
		return frame, err
	}
	return ssh.Terminal(ctx, req)
}
