// Package deviceagent shares Clara Code's Cloud login and serves foreground device connections.
package deviceagent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"clara/internal/filelock"
)

var ErrRevoked = errors.New("the Cloud session was revoked")

type State string

const (
	Connecting   State = "Connecting"
	Connected    State = "Connected"
	Reconnecting State = "Reconnecting"
	Paused       State = "Paused"
	Disconnected State = "Disconnected"
)

// Run holds the device lock independently of sign-in. Canceling the foreground
// process only disconnects the device and leaves the Cloud session available.
func Run(ctx context.Context, home string, showURL func(string), update func(State)) error {
	if err := os.MkdirAll(cloudFile(home, ""), 0700); err != nil {
		return err
	}
	lock, err := filelock.Try(cloudFile(home, "device.lock"))
	if errors.Is(err, filelock.ErrBusy) {
		return fmt.Errorf("device already running: %w", err)
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	session, err := Login(ctx, home, "", showURL)
	if err != nil {
		return err
	}
	if update == nil {
		update = func(State) {}
	}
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
				return nil
			}
			cleared, err := invalidate(ctx, home, session.Token)
			if err != nil || !cleared {
				return err
			}
			return ErrRevoked
		case <-check.C:
			current, err := ReadSession(home)
			if err != nil || current != session {
				cancel()
				<-done
				return err
			}
		}
	}
}
