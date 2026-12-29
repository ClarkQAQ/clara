package terminal

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"clara/pkg/codemode"
	"clara/pkg/tool/shell"
)

// The remote host only needs POSIX Python 3. The SSH channel is a stateless
// request transport. The PTY owner, its log and input receipts live remotely.
//
//go:embed terminal_host.py
var remoteTerminalHost string

func Remote(ctx context.Context, s shell.Runner, req Request) (Frame, error) {
	var frame Frame
	if req.Op == "detach" {
		return frame, nil
	}
	var command strings.Builder
	command.WriteString("exec python3 -c ")
	shell.WriteQuotedWord(&command, remoteTerminalHost)
	input, err := json.Marshal(req)
	if err != nil {
		return frame, err
	}
	process, err := s.Start(ctx, shell.Spec{Command: command.String(), NoTimeout: true})
	if err != nil {
		return frame, err
	}
	defer process.Close()
	uncertain := func(err error) error {
		if err == nil || req.Op == "read" {
			return err
		}
		return fmt.Errorf("%w: SSH terminal request interrupted: %w", codemode.ErrUncertain, err)
	}
	if err = process.Write(ctx, string(input)+"\n"); err != nil {
		return frame, uncertain(err)
	}
	var out strings.Builder
	for {
		poll, err := process.Poll(ctx, time.Second)
		out.WriteString(poll.Output)
		if err != nil {
			return frame, uncertain(err)
		}
		if !poll.Running {
			if poll.ExitCode != 0 {
				return frame, fmt.Errorf("SSH terminal host (requires Python 3): %s", strings.TrimSpace(out.String()))
			}
			err = json.Unmarshal([]byte(out.String()), &frame)
			return frame, uncertain(err)
		}
	}
}
