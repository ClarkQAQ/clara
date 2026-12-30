package sshclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Endpoint describes one SSH host. RememberHost persists the first trusted fingerprint.
type Endpoint struct {
	ConnectTimeout                        time.Duration
	Alias, Address, Username, Fingerprint string
	PrivateKey                            []byte
	RememberHost                          func(context.Context, string) error
}

type Error struct {
	Stage string
	Alias string
	Err   error
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s (%s): %v", e.Stage, e.Alias, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

func FailureDetails(err error) (stage, alias string) {
	var staged *Error
	if errors.As(err, &staged) {
		return staged.Stage, staged.Alias
	}
	return "configuration", ""
}

// Route contains all jump hosts in connection order, followed by the destination.
type Route []Endpoint

// DialContext opens a connection to the final endpoint for an SSH or SFTP client.
// Closing that connection also releases every intermediate transport.
func (route Route) DialContext(ctx context.Context, network, _ string) (net.Conn, error) {
	if len(route) == 0 {
		return nil, errors.New("empty SSH route")
	}
	var upstream jumpClient
	for _, hop := range route[:len(route)-1] {
		connection, err := upstream.dial(ctx, network, hop, "jump-auth")
		if err != nil {
			return nil, err
		}
		client, err := openJump(ctx, connection, hop)
		if err != nil {
			return nil, &Error{Stage: "jump-auth", Alias: hop.Alias, Err: err}
		}
		upstream = jumpClient{client: client, alias: hop.Alias}
	}
	return upstream.dial(ctx, network, route[len(route)-1], "target-auth")
}

type jumpClient struct {
	client *ssh.Client
	alias  string
}

func (j jumpClient) dial(ctx context.Context, network string, host Endpoint, authStage string) (net.Conn, error) {
	if j.client == nil {
		connection, err := (&net.Dialer{}).DialContext(ctx, network, host.Address)
		if err != nil {
			return nil, &Error{Stage: authStage, Alias: host.Alias, Err: err}
		}
		return connection, nil
	}
	connection, err := j.client.DialContext(ctx, network, host.Address)
	if err != nil {
		_ = j.client.Close()
		return nil, &Error{Stage: "forward", Alias: j.alias, Err: err}
	}
	return &jumpConnection{Conn: connection, jump: j.client}, nil
}

func openJump(ctx context.Context, connection net.Conn, host Endpoint) (*ssh.Client, error) {
	signer, err := ssh.ParsePrivateKey(host.PrivateKey)
	if err != nil {
		_ = connection.Close()
		return nil, errors.New("invalid SSH identity")
	}
	stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stop()
	client, channels, requests, err := ssh.NewClientConn(connection, host.Address, &ssh.ClientConfig{
		User: host.Username, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: host.HostKeyCallback(ctx),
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

// HostKeyCallback verifies the configured fingerprint or records the first observed key.
func (host Endpoint) HostKeyCallback(ctx context.Context) ssh.HostKeyCallback {
	fingerprint := host.Fingerprint
	deadline := time.Now().Add(host.ConnectTimeout)
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		observed := ssh.FingerprintSHA256(key)
		if fingerprint != "" {
			return CheckFingerprint(fingerprint, observed)
		}
		if host.RememberHost == nil {
			return errors.New("missing SSH host fingerprint callback")
		}
		learnCtx := ctx
		if host.ConnectTimeout > 0 {
			var cancel context.CancelFunc
			learnCtx, cancel = context.WithDeadline(ctx, deadline)
			defer cancel()
		}
		if err := host.RememberHost(learnCtx, observed); err != nil {
			return err
		}
		// Rekeying continues to verify the accepted key after the dial context expires.
		fingerprint = observed
		return nil
	}
}

var ErrFingerprintMismatch = errors.New("SSH host key does not match the trusted fingerprint")

func CheckFingerprint(expected, observed string) error {
	if expected != observed {
		return ErrFingerprintMismatch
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
