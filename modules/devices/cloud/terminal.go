package device

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"

	ent "clara/ent/cloud"
	"clara/internal/apperror"
	"clara/pkg/codemode"
	"clara/pkg/tool/terminal"
	"clara/pkg/util/sshclient"
	"golang.org/x/crypto/ssh"
)

var errTerminalTargetChanged = apperror.Wrap(ErrDeviceChanged, "terminal_target_changed", "The original SSH host or login for this terminal could not be verified.", nil)
var errSSHTerminalOffline = apperror.New("device_offline", "SSH terminal host is unavailable")

// Classify transport errors after route resolution. A database connection
// failure while looking up the route is not evidence of an offline SSH host.
func sshTerminalFailure(err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	if errors.Is(err, sshclient.ErrFingerprintMismatch) {
		return errors.Join(errTerminalTargetChanged, err)
	}
	var transport *net.OpError
	var channel *ssh.OpenChannelError
	channelRejected := errors.As(err, &channel)
	if errors.As(err, &transport) || errors.Is(err, io.EOF) || errors.Is(err, context.DeadlineExceeded) ||
		channelRejected && channel.Reason == ssh.ConnectionFailed {
		return errors.Join(errSSHTerminalOffline, err)
	}
	stage, _ := sshclient.FailureDetails(err)
	if errors.Is(err, sshclient.ErrHandshake) || stage == "jump-auth" || channelRejected {
		return apperror.Wrap(errors.Join(fs.ErrPermission, err), "terminal_ssh_access", "Unable to log in to the SSH host. Check the username and key.", nil)
	}
	return err
}

// Listing a window and scheduling its shutdown must not suspend the agent's
// turn. Keep the original login pin but isolate these transport outcomes.
func terminalContext(ctx context.Context, id string, req terminal.Request) context.Context {
	if !req.Passive && !req.AllowPendingClose {
		return ctx
	}
	if req.Passive {
		ctx = withoutToolWorkspace(ctx)
	}
	if ctx.Value(monitorKey{}) != nil {
		ctx, _ = MonitorDesktops(ctx, &DesktopIdentity{ID: id, Session: desktopSession(ctx, id)})
	}
	return context.WithValue(ctx, finishFrameKey{}, true)
}

// TerminalClosePending distinguishes an unreachable host or a lost reply
// from a rejected operation. Only a close by stable terminal ID is retried.
func TerminalClosePending(scheme string, err error) bool {
	switch scheme {
	case "device":
		return errors.Is(err, errOffline) || errors.Is(err, errPaused) || errors.Is(err, codemode.ErrUncertain)
	case "ssh":
		return errors.Is(err, errTerminalTargetChanged) || ent.IsNotFound(err) ||
			errors.Is(err, ErrJumpUnavailable) || errors.Is(err, codemode.ErrUncertain) || errors.Is(err, errSSHTerminalOffline)
	}
	return false
}
