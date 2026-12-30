package device

import (
	"context"
	"encoding/json"
	"errors"

	"clara/internal/apperror"
	"clara/pkg/appwire"
	"clara/pkg/appwire/desktop"
	"clara/pkg/codemode"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/tool/shell"
	"clara/pkg/tool/terminal"
	"clara/pkg/util/errs"
)

func (s *Service) desktop(ctx context.Context, account, id string) (*desktopLink, error) {
	if s != nil {
		if l := s.desktops.lookup(desktopKey{account, id}); l != nil {
			if expected := desktopSession(ctx, id); expected != "" && l.session != expected {
				return nil, desktopFailure(ctx, id, DesktopSessionChanged, errors.New("the original device login changed"))
			}
			return l, nil
		}
	}
	return nil, desktopFailure(ctx, id, DesktopNotDispatched, errOffline)
}

func (s *Service) DesktopCommand(ctx context.Context, account, id string, spec shell.Spec) (shell.CommandResult, error) {
	link, err := s.desktop(ctx, account, id)
	if err != nil {
		return shell.CommandResult{}, err
	}
	if !link.hello.OutputChunks {
		// An incompatible connection cannot recover by waiting for the device.
		return shell.CommandResult{}, errs.New(errs.CodeUnsupported, "Command not sent. Update Clara Code on the device and restart the connector to support chunked output.")
	}
	request, err := desktop.Command(appwire.DesktopRequest{Method: "exec", OutputChunks: true, Path: corefs.Path(spec.Workdir),
		Command: spec.Command, Env: spec.Env, Timeout: spec.Timeout, MaxOutput: spec.MaxOutput}, link.hello.CommandChunks)
	if err != nil {
		return shell.CommandResult{}, err
	}
	ctx = context.WithValue(ctx, desktopWorkdirKey{}, spec.Workdir)
	r, err := link.call(ctx, request)
	return shell.CommandResult{Output: r.Output, ExitCode: r.ExitCode, TimedOut: r.TimedOut, ShellExitAfter: r.ShellExitAfter, StreamError: r.StreamError}, err
}

// DesktopFiles pins a file operation to one connection, even across a reconnect.
func (s *Service) DesktopFiles(ctx context.Context, account, id string) (corefs.FS, func() error, error) {
	link, err := s.desktop(ctx, account, id)
	if err != nil {
		return nil, nil, err
	}
	return &desktop.Files{Hello: link.hello, Call: link.callReader}, func() error { return nil }, nil
}

func (s *Service) DesktopTerminal(ctx context.Context, account, id string, req terminal.Request) (terminal.Frame, error) {
	var reply terminal.Frame
	if req.Op == "detach" {
		return reply, nil
	}
	ctx = terminalContext(ctx, id, req)
	link, err := s.desktop(ctx, account, id)
	if err != nil {
		return reply, err
	}
	if !link.hello.Terminals || !link.hello.OutputChunks {
		return reply, errs.New(errs.CodeUnsupported, "Interactive terminals require a newer Clara Code connector. Single commands remain available.")
	}
	method := "terminal"
	if req.Op == "read" {
		method = "terminal.read"
	}
	data, err := json.Marshal(req)
	if err != nil {
		return reply, err
	}
	response, err := link.call(ctx, appwire.DesktopRequest{Method: method, OutputChunks: true, Data: data})
	if err != nil {
		if detail, ok := apperror.Details(err); ok && detail.Reason == DesktopOutcomeUnknown {
			err = errors.Join(codemode.ErrUncertain, err)
		}
		return reply, err
	}
	err = json.Unmarshal([]byte(response.Output), &reply)
	return reply, err
}
