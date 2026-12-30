package device

import (
	"context"
	"errors"

	ent "clara/ent/cloud"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/tool/fs/sftp"
	"clara/pkg/tool/shell"
	"clara/pkg/tool/terminal"
	"clara/pkg/util/sshclient"
)

func (s *Service) Runner(ctx context.Context, account, alias string) (shell.Runner, error) {
	_, runner, err := s.runner(ctx, account, alias)
	if err != nil {
		return nil, err
	}
	return runner, nil
}

func (s *Service) runner(ctx context.Context, account, alias string) (*ent.Device, deviceRunner, error) {
	access := s.sshContext()
	row, route, err := s.resolve(ctx, account, alias, false)
	return row, deviceRunner{access: access, route: route, account: account}, err
}

type deviceRunner struct {
	access  context.Context
	route   sshclient.Route
	account string
}

func (r deviceRunner) Start(ctx context.Context, spec shell.Spec) (shell.Process, error) {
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
	recordActivity(ctx, r.account, "ssh", r.route[len(r.route)-1].Alias, spec.Workdir)
	return &deviceProcess{Process: process, release: release}, nil
}

type deviceProcess struct {
	shell.Process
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
	recordActivity(ctx, account, "ssh", alias, "")
	return remote, func() error {
		defer release()
		return close()
	}, nil
}

func files(ctx context.Context, route sshclient.Route) (corefs.FS, func() error, error) {
	host := route[len(route)-1]
	remote, err := sftp.Dial(ctx, sftp.Config{
		Address: host.Address, User: host.Username, PrivateKey: host.PrivateKey, Root: "/",
		HostKeyCallback: host.HostKeyCallback(ctx), Timeout: host.ConnectTimeout, TransferIdle: host.ConnectTimeout, DialContext: route.DialContext,
	})
	if err != nil {
		var staged *sshclient.Error
		switch {
		case errors.As(err, &staged):
			return nil, nil, err
		case errors.Is(err, sftp.ErrSSHHandshake):
			return nil, nil, &sshclient.Error{Stage: "target-auth", Alias: host.Alias, Err: err}
		default:
			return nil, nil, &sshclient.Error{Stage: "sftp", Alias: host.Alias, Err: err}
		}
	}
	stop := context.AfterFunc(ctx, func() { _ = remote.Close() })
	return remote, func() error {
		stop()
		return remote.Close()
	}, nil
}

func (r deviceRunner) ssh(ctx context.Context) (*shell.SSH, error) {
	host := r.route[len(r.route)-1]
	return shell.NewSSH(shell.SSHConfig{
		Address: host.Address, User: host.Username, PrivateKey: host.PrivateKey,
		HostKeyCallback: host.HostKeyCallback(ctx), Timeout: host.ConnectTimeout, DialContext: r.route.DialContext,
	})
}

func (s *Service) SSHTerminal(ctx context.Context, account, alias string, req terminal.Request) (terminal.Frame, error) {
	var frame terminal.Frame
	if req.Op == "detach" {
		return frame, nil
	}
	if req.Op == "close" && (req.SSHTarget.Fingerprint == "" || req.SSHTarget.Username == "") {
		return frame, errTerminalTargetChanged
	}
	_, runner, err := s.runner(ctx, account, alias)
	if err != nil {
		return frame, err
	}
	host := &runner.route[len(runner.route)-1]
	target := terminal.SSHTarget{Username: host.Username, Fingerprint: host.Fingerprint}
	if req.SSHTarget != (terminal.SSHTarget{}) && req.SSHTarget != target {
		return frame, errTerminalTargetChanged
	}
	// A first-use fingerprint is only known once the handshake succeeds.
	if req.Op == "open" && host.Fingerprint == "" {
		remember := host.RememberHost
		host.RememberHost = func(ctx context.Context, fingerprint string) error {
			if err := remember(ctx, fingerprint); err != nil {
				return err
			}
			target.Fingerprint = fingerprint
			return nil
		}
	}
	if req.Passive {
		ctx = withoutToolWorkspace(ctx)
	}
	frame, err = terminal.Remote(ctx, runner, req)
	frame.SSHTarget = target
	if err != nil {
		return frame, sshTerminalFailure(err)
	}
	return frame, err
}
