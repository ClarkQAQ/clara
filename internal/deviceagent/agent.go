// Package deviceagent connects a local device to Clara Cloud.
package deviceagent

import (
	"context"
	"log/slog"
	"os"
)

type Action int

const (
	Authorize Action = iota
	Logout
)

type State int

const (
	SignedOut State = iota
	Authorizing
	Connecting
	Connected
	Reconnecting
	Paused
)

type Status struct {
	State    State
	Instance string
	Err      error
}

type Agent struct {
	path   string
	lock   *os.File
	config configuration
}

// Run serializes authorization and device connections. Canceling ctx only
// disconnects the device, so the next launch can resume the same session.
func (a *Agent) Run(ctx context.Context, actions <-chan Action, openBrowser func(string) error, update func(Status)) error {
	var lastErr error
	for ctx.Err() == nil {
		if a.config.Token == "" {
			update(Status{State: SignedOut, Instance: a.config.Instance, Err: lastErr})
			select {
			case <-ctx.Done():
				return nil
			case action, ok := <-actions:
				if !ok {
					return nil
				}
				if action != Authorize {
					continue
				}
			}
			update(Status{State: Authorizing, Instance: a.config.Instance})
			lastErr = a.authorize(ctx, actions, openBrowser)
			continue
		}
		config := a.config
		connected, cancel := context.WithCancel(ctx)
		done := make(chan bool, 1)
		go func() {
			done <- connect(connected, config, func(state State) {
				update(Status{State: state, Instance: config.Instance})
			})
		}()
		var logout, revoked bool
	wait:
		for {
			select {
			case revoked = <-done:
				break wait
			case action, ok := <-actions:
				if ok && action != Logout {
					continue
				}
				logout = ok
				cancel()
				revoked = <-done
				break wait
			}
		}
		cancel()
		if !logout && !revoked {
			return nil
		}
		if err := a.save(configuration{Device: config.Device, Instance: config.Instance}); err != nil {
			return err
		}
		if logout && !revoked {
			if err := revoke(ctx, config); err != nil {
				slog.Warn("Could not revoke the device session on Cloud", "error", err)
			}
		}
	}
	return nil
}
