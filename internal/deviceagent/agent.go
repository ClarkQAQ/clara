// Package deviceagent shares Clara Code's Cloud login and serves device connections.
package deviceagent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"clara/pkg/util/filelock"
)

var ErrRevoked = errors.New("the Cloud session was revoked")

type State string

const (
	SigningIn    State = "Signing in"
	SignedOut    State = "Signed out"
	SigningOut   State = "Signing out"
	Connecting   State = "Connecting"
	Connected    State = "Connected"
	Reconnecting State = "Reconnecting"
	Paused       State = "Paused"
	Disconnected State = "Disconnected"
)

type Action int

const (
	SignIn Action = iota
	SignOut
)

type Status struct {
	State    State
	Instance string
	URL      string
	Err      error
}

// Connector owns the device lock even while its tray is signed out.
type Connector struct {
	home string
	lock *os.File
}

func Open(home string) (*Connector, error) {
	if err := os.MkdirAll(CloudDir(home), 0700); err != nil {
		return nil, err
	}
	lock, err := filelock.Try(filepath.Join(CloudDir(home), "device.lock"))
	if errors.Is(err, filelock.ErrBusy) {
		return nil, fmt.Errorf("device already running: %w", err)
	}
	if err != nil {
		return nil, err
	}
	return &Connector{home: home, lock: lock}, nil
}

func (c *Connector) Close() error {
	return c.lock.Close()
}

// Run serves one foreground connection without a tray.
func Run(ctx context.Context, home string, showURL func(string), update func(State)) error {
	c, err := Open(home)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.ServeForeground(ctx, showURL, update)
}

// ServeForeground connects without the interactive tray or its sign-in loop.
func (c *Connector) ServeForeground(ctx context.Context, showURL func(string), update func(State)) error {
	session, err := Login(ctx, c.home, "", showURL)
	if err != nil {
		return err
	}
	if update == nil {
		update = func(State) {}
	}
	_, err = c.serve(ctx, session, nil, update)
	return err
}

// Run starts with the shared login. Only an explicit tray sign-out or a
// failed login leaves the connector waiting for another sign-in.
func (c *Connector) Run(ctx context.Context, actions <-chan Action, update func(Status)) error {
login:
	for ctx.Err() == nil {
		update(Status{State: SigningIn})
		session, err := Login(ctx, c.home, "", func(address string) {
			update(Status{State: SigningIn, URL: address})
		})
		if err == nil {
			signOut, serveErr := c.serve(ctx, session, actions, func(state State) {
				update(Status{State: state, Instance: session.Instance})
			})
			if !signOut {
				return serveErr
			}
			update(Status{State: SigningOut, Instance: session.Instance})
			var cleared bool
			cleared, err = logoutSession(ctx, c.home, session)
			if !cleared {
				return err
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		if actions == nil {
			return err
		}
		update(Status{State: SignedOut, Instance: session.Instance, Err: err})
		for {
			select {
			case <-ctx.Done():
				return nil
			case action, ok := <-actions:
				if !ok {
					return nil
				}
				if action == SignIn {
					continue login
				}
			}
		}
	}
	return nil
}

// serve drains the previous connection before its caller changes the login.
func (c *Connector) serve(ctx context.Context, session Session, actions <-chan Action, update func(State)) (bool, error) {
	defer update(Disconnected)
	connected, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan bool, 1)
	go func() { done <- connect(connected, session, update) }()
	// A local logout or instance switch must also stop an offline connector.
	check := time.NewTicker(time.Second)
	defer check.Stop()
	for {
		select {
		case revoked := <-done:
			if !revoked {
				return false, nil
			}
			cleared, err := invalidate(ctx, c.home, session.Token)
			if err != nil || !cleared {
				return false, err
			}
			return false, ErrRevoked
		case action, ok := <-actions:
			if ok && action != SignOut {
				continue
			}
			cancel()
			<-done
			return ok, nil
		case <-check.C:
			current, err := ReadSession(c.home)
			if err != nil || current != session {
				cancel()
				<-done
				return false, err
			}
		}
	}
}
