package node

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"clara/internal/selected/containers/cloud/spec"
	"clara/pkg/tool/terminal"
	"github.com/ClarkQAQ/podkit"
)

type terminalWriter func([]byte) (int, error)

func (w terminalWriter) Write(b []byte) (int, error) { return w(b) }
func (terminalWriter) Close() error                  { return nil }

func testWindow(write terminalWriter) *window {
	return &window{p: &podkit.Process{Stdin: write}, accepted: map[string]error{}, stopped: make(chan struct{})}
}

func testTerminal(w *window) *instance {
	return &instance{vm: &podkit.VM{}, c: spec.Container{Grant: "active"}, windows: map[string]*window{"w": w}}
}

func TestTerminalBlockedInputDoesNotDelayExpiry(t *testing.T) {
	_, i, q := runtimeFixture(t)
	writing := make(chan struct{})
	unblock := make(chan struct{})
	w := testWindow(func(p []byte) (int, error) {
		close(writing)
		<-unblock
		return len(p), nil
	})
	i.mu.Lock()
	i.windows["w"] = w
	i.mu.Unlock()
	result := make(chan error, 1)
	go func() {
		_, err := i.terminal(t.Context(), terminal.Request{Op: "write", ID: "w", Key: "one", Input: "a"}, q)
		result <- err
	}()
	<-writing
	stopped := make(chan bool, 1)
	go func() {
		i.mu.Lock()
		defer i.mu.Unlock()
		now := time.Now()
		i.c.ValidUntil = now.UnixMilli()
		i.check(now)
		stopped <- i.vm == nil && i.c.StopReason == "expired"
	}()
	select {
	case ok := <-stopped:
		close(unblock)
		if !ok {
			t.Fatal("grant expiry did not stop the VM")
		}
	case <-time.After(5 * time.Second):
		close(unblock)
		t.Fatal("stdin blocked expiry")
	}
	if err := <-result; !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("input survived stop: %v", err)
	}
}

func TestTerminalInputOrderAndDeduplication(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var input bytes.Buffer
		var writes atomic.Int32
		w := testWindow(func(data []byte) (int, error) {
			writes.Add(1)
			return input.Write(data)
		})
		i := testTerminal(w)
		send := func(ctx context.Context, key, value string, pauses ...int) <-chan error {
			done := make(chan error, 1)
			go func() {
				_, err := i.terminal(ctx, terminal.Request{Op: "send", ID: "w", Key: key, Input: value, Pauses: pauses}, Request{})
				done <- err
			}()
			synctest.Wait()
			return done
		}
		first := send(t.Context(), "one", "abc", 1, 2)
		if !i.mu.TryLock() {
			t.Fatal("pause held the instance lock")
		}
		i.mu.Unlock()
		duplicate := send(t.Context(), "one", "abc", 1, 2)
		ctx, cancel := context.WithCancel(t.Context())
		canceled := send(ctx, "canceled", "x")
		second := send(t.Context(), "two", "d")
		cancel()
		if err := <-canceled; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if n := writes.Load(); n != 1 {
			t.Fatalf("interleaved input: %d writes during the first pause", n)
		}
		for _, done := range []<-chan error{first, duplicate, second} {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if input.String() != "abcd" || len(w.pending) != 0 {
			t.Fatalf("received %q, pending %d", input.String(), len(w.pending))
		}
		if err := <-send(t.Context(), "bad", "e", 1, 2); !errors.Is(err, fs.ErrInvalid) || input.String() != "abcd" {
			t.Fatalf("malformed request wrote a prefix: %q %v", input.String(), err)
		}
		ctx, cancel = context.WithCancel(t.Context())
		interrupted := send(ctx, "three", "ef", 1)
		cancel()
		if err := <-interrupted; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if err := <-send(t.Context(), "three", "ef", 1); !errors.Is(err, context.Canceled) || input.String() != "abcde" {
			t.Fatalf("replayed partial input: %q %v", input.String(), err)
		}
	})
}

func TestTerminalObservationLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := testWindow(nil)
		i := testTerminal(w)
		request := func(op string, background bool) {
			t.Helper()
			if _, err := i.terminal(t.Context(), terminal.Request{ID: "w", Op: op, Background: background}, Request{}); err != nil {
				t.Fatal(err)
			}
		}
		request("read", true)
		if i.hasTerminal(time.Now()) {
			t.Fatal("background poll attached a window")
		}
		request("open", false)
		first := time.Now().Add(90 * time.Second)
		if !w.until.Equal(first) {
			t.Fatal(w.until)
		}
		time.Sleep(60 * time.Second)
		request("read", false)
		expires := time.Now().Add(90 * time.Second)
		if !w.until.Equal(expires) {
			t.Fatal("foreground read did not renew lease")
		}
		time.Sleep(89 * time.Second)
		request("read", true)
		if !i.hasTerminal(time.Now()) || !w.until.Equal(expires) {
			t.Fatal("background poll changed a lease")
		}
		time.Sleep(3 * time.Second)
		if i.hasTerminal(time.Now()) || w.connected || !i.lastIdle.Equal(expires) || i.windows["w"] != w {
			t.Fatal("expired lease lost PTY or idle boundary")
		}
		request("read", true)
		if w.connected {
			t.Fatal("background read reconnected an expired lease")
		}
		request("send", false)
		if !w.connected {
			t.Fatal("input did not reconnect")
		}
		request("detach", false)
		if w.connected || !i.lastIdle.Equal(time.Now()) {
			t.Fatal("detach did not immediately release lease")
		}
		request("read", false)
		now := w.until
		i.lastIdle = now.Add(time.Second)
		if i.hasTerminal(now) || !i.lastIdle.After(now) {
			t.Fatal("expired lease rewound newer activity")
		}
	})
}

func TestShellEnvironment(t *testing.T) {
	override := map[string]string{"A": "new"}
	env := shellEnv(nil, override)
	if env["A"] != "new" {
		t.Fatal(env)
	}
	env["A"] = "local"
	base := map[string]string{"A": "old", "B": "keep"}
	env = shellEnv(base, override)
	if env["A"] != "new" || env["B"] != "keep" || base["A"] != "old" {
		t.Fatalf("merged=%v base=%v", env, base)
	}
}
