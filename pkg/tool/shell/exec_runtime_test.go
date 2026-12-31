package shell

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/internal/tooltest"
	"golang.org/x/crypto/ssh"
)

// Simulate only the OS child. Real process waits do not advance synctest time.
type timedChild struct{ starts int }

func (r *timedChild) Start(ctx context.Context, spec Spec) (Process, error) {
	r.starts++
	ctx, cancel := context.WithCancel(ctx)
	in, stdin := io.Pipe()
	p := &localProcess{
		cancel: cancel, kill: func() error { cancel(); return nil },
		processIO: processIO{stdin: stdin, started: time.Now(), done: make(chan struct{}), output: newCapture(spec.MaxOutput)},
	}
	p.output.ready = make(chan struct{}, 1)
	go func() {
		defer in.Close()
		defer close(p.done)
		_, _ = io.WriteString(p.output, "start")
		select {
		case <-ctx.Done():
			p.markTimedOut()
			p.finish(-1, nil, 0)
		case <-time.After(35 * time.Minute):
			_, _ = io.WriteString(p.output, "-finish")
			p.finish(0, nil, 0)
		}
	}()
	return p, nil
}

func TestLocalShellCommandRuntime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runner := new(timedChild)
		commands := NewCommands(runner)
		defer commands.Close()
		for _, tc := range []struct {
			args, want string
			elapsed    time.Duration
			timedOut   bool
		}{
			{`{"command":"fixture"}`, "start-finish", 35 * time.Minute, false},
			{`{"command":"fixture","timeout":120}`, "start", 2 * time.Minute, true},
		} {
			store := tooltest.Store{}
			ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Timeout: 45 * time.Minute, Store: store})
			task, cancel := context.WithTimeout(ctx, core.ToolLimitsFrom(ctx).Timeout)
			start := time.Now()
			result, err := commands.Shell().Run(task, model.ToolCall{Input: tc.args})
			cancel()
			details := OutputDetails(result.Metadata)
			if err != nil || details == nil || details.TimedOut != tc.timedOut || store[details.Ref] != tc.want || strings.Count(result.Content, "start") != 1 || time.Since(start) != tc.elapsed {
				t.Fatalf("after %v: %+v %v", time.Since(start), result, err)
			}
		}
		if runner.starts != 2 {
			t.Fatalf("executed %d times", runner.starts)
		}
	})
}

func TestSSHCommandRuntime(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, limit := range []time.Duration{0, 2 * time.Minute} {
		t.Run(limit.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server := &ssh.ServerConfig{NoClientAuth: true}
				server.AddHostKey(signer)
				// Both SSH endpoints write their version before reading the peer.
				// Forward each direction independently on the virtual clock.
				left, client := net.Pipe()
				right, peer := net.Pipe()
				defer client.Close()
				defer peer.Close()
				go func() { defer right.Close(); _, _ = io.Copy(right, left) }()
				go func() { defer left.Close(); _, _ = io.Copy(left, right) }()
				var calls atomic.Int32
				go func() {
					defer peer.Close()
					conn, channels, requests, err := ssh.NewServerConn(peer, server)
					if err != nil {
						t.Error(err)
						return
					}
					defer conn.Close()
					go ssh.DiscardRequests(requests)
					for incoming := range channels {
						channel, reqs, err := incoming.Accept()
						if err != nil {
							t.Error(err)
							return
						}
						req := <-reqs
						if req == nil || req.Type != "exec" {
							t.Error("expected exec")
							return
						}
						calls.Add(1)
						if err := req.Reply(true, nil); err != nil {
							t.Error(err)
							return
						}
						_, _ = io.WriteString(channel, "start")
						select {
						case <-reqs:
							return
						case <-time.After(35 * time.Minute):
							_, _ = io.WriteString(channel, "-finish")
							_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{0}))
							_ = channel.Close()
						}
					}
				}()
				runner, err := NewSSH(SSHConfig{User: "fixture", Address: "fixture:22", Password: "fixture", HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()),
					DialContext: func(context.Context, string, string) (net.Conn, error) { return client, nil },
				})
				if err != nil {
					t.Fatal(err)
				}
				ctx := core.WithToolLimits(t.Context(), core.ToolLimits{Timeout: 45 * time.Minute})
				start := time.Now()
				proc, err := runner.Start(ctx, Spec{Command: "fixture", Timeout: limit})
				if err != nil {
					t.Fatal(err)
				}
				defer proc.Close()
				got, err := proc.Poll(ctx, 46*time.Minute)
				want, elapsed := "start-finish", 35*time.Minute
				if limit != 0 {
					want, elapsed = "start", limit
				}
				if err != nil || got.Running || got.TimedOut != (limit != 0) || got.Output != want || calls.Load() != 1 || time.Since(start) != elapsed {
					t.Fatalf("after %v: %+v %v", time.Since(start), got, err)
				}
				if next, err := proc.Poll(ctx, time.Second); err != nil || next.Output != "" {
					t.Fatalf("replayed output %+v: %v", next, err)
				}
			})
		})
	}
}
