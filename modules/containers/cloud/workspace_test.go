package container

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"sync"
	"testing"
	"time"

	"clara/internal/selected/containers/cloud/control"
	"clara/internal/selected/containers/cloud/control/ledger"
	"clara/internal/selected/containers/cloud/node"
	"clara/internal/selected/containers/cloud/spec"
	store "clara/internal/store/cloud"
)

type wakeNode struct {
	usage                             spec.Usage
	mu                                sync.Mutex
	launches, commands, writes, reads int
}

func (n *wakeNode) Call(ctx context.Context, q node.Request, _ io.Reader) (node.Reply, error) {
	if err := ctx.Err(); err != nil {
		return node.Reply{}, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	switch q.Op {
	case "status":
		return node.Reply{Instance: &spec.Container{Status: "running", Desired: "running", RunID: "first", Usage: n.usage}}, nil
	case "sync":
		c := *q.Instance
		if c.Desired == "running" && c.Wait == "" && c.Status != "running" {
			n.launches++
			c.Status = "running"
			c.RunID = "run"
		}
		return node.Reply{Instance: &c}, nil
	case "shell":
		n.commands++
	case "write":
		n.writes++
	case "read":
		n.reads++
	default:
		return node.Reply{}, fs.ErrInvalid
	}
	return node.Reply{}, nil
}

func wakeFixture(t *testing.T) (*Service, *wakeNode) {
	t.Helper()
	ctx := t.Context()
	db, err := store.Initialize(ctx, store.Config{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	n := new(wakeNode)
	s := &Service{db: db, ctl: control.New(db), ctx: ctx, clients: map[string]node.Client{"n": n}, waits: make(map[string]*wake), kick: make(chan struct{}, 1)}
	if err := s.change(ctx, func(st *spec.State) error {
		st.Images["img"] = &spec.Image{ID: "img"}
		st.Nodes["n"] = &spec.Node{ID: "n", CPUs: 1, MemoryMiB: 256, DiskMiB: 2048, Online: true, ImageIDs: []string{"img"}}
		p := spec.Policy{NodeID: "n", CPUs: 1, MemoryMiB: 256, DiskMiB: 512}
		p.Normalize()
		st.Containers["c"] = &spec.Container{ID: "c", ImageID: "img", NodeID: "n", AccountID: "owner", Grant: "active", Desired: "stopped", Status: "stopped", StopReason: "idle", Source: "manual", Policy: p, Applied: p, Revision: 1, GrantVersion: 1, BindingVersion: 1}
		st.Holds["order"] = []spec.Hold{{NodeID: "n", CPUs: 1, MemoryMiB: 256}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return s, n
}

func startRequest(t *testing.T, s *Service, op string) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { _, err := s.call(ctx, "owner", "c", true, node.Request{Op: op}, nil); done <- err }()
	return cancel, done
}

func queued(t *testing.T, s *Service, count int) *spec.Container {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		s.mu.Lock()
		matches := s.waits["c"] != nil && len(s.waits["c"].waiting) == count
		s.mu.Unlock()
		if matches {
			st, err := s.ctl.Snapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			c := st.Containers["c"]
			if c.WakeID == "" || c.Wait != "capacity" || c.Desired != "running" {
				t.Fatalf("missing queued wake: %+v", c)
			}
			return c
		}
		select {
		case <-ctx.Done():
			t.Fatal("request did not queue")
		case <-s.kick:
		}
	}
}

func finishRequest(t *testing.T, done <-chan error, expected error) {
	t.Helper()
	select {
	case err := <-done:
		if !errors.Is(err, expected) {
			t.Fatalf("request returned %v, want %v", err, expected)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("request did not complete")
	}
}

func TestSharedWakeCancellation(t *testing.T) {
	s, n := wakeFixture(t)
	ctx := t.Context()
	cancelShell, shell := startRequest(t, s, "shell")
	first := queued(t, s, 1)
	_, write := startRequest(t, s, "write")
	second := queued(t, s, 2)
	if second.WakeID != first.WakeID || second.Revision != first.Revision {
		t.Fatal("duplicate wake")
	}
	cancelShell()
	finishRequest(t, shell, context.Canceled)
	if queued(t, s, 1).WakeID != first.WakeID {
		t.Fatal("one canceled request revoked a shared wake")
	}
	if err := s.change(ctx, func(st *spec.State) error { delete(st.Holds, "order"); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.sync(ctx, "c"); err != nil {
		t.Fatal(err)
	}
	finishRequest(t, write, nil)
	if n.launches != 1 || n.commands != 0 || n.writes != 1 {
		t.Fatalf("unexpected dispatches: starts %d commands %d writes %d", n.launches, n.commands, n.writes)
	}
}

func TestCancelLastWakeBeforeDispatch(t *testing.T) {
	s, n := wakeFixture(t)
	ctx := t.Context()
	cancelShell, shell := startRequest(t, s, "shell")
	cancelWrite, write := startRequest(t, s, "write")
	queued(t, s, 2)
	if err := s.change(ctx, func(st *spec.State) error { delete(st.Holds, "order"); return nil }); err != nil {
		t.Fatal(err)
	}
	ready, err := s.ctl.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	prior := ready.Containers["c"]
	if prior.Wait != "" || prior.WakeID == "" {
		t.Fatal("expected wake ready for dispatch")
	}
	cancelShell()
	cancelWrite()
	finishRequest(t, shell, context.Canceled)
	finishRequest(t, write, context.Canceled)
	if err := s.claimWake(ctx, prior); !errors.Is(err, context.Canceled) {
		t.Fatalf("stale wake after image distribution: %v", err)
	}
	if err := s.sync(ctx, "c"); err != nil {
		t.Fatal(err)
	}
	st, err := s.ctl.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c := st.Containers["c"]; c.Desired != "stopped" || c.WakeID != "" || !ledger.Fits(&st, st.Nodes["n"], 1, 256, 0) {
		t.Fatalf("canceled wake retained capacity: %+v", c)
	}
	if n.launches+n.commands+n.writes != 0 {
		t.Fatal("canceled operation reached node")
	}
}

func TestExplicitStartSurvivesWakeCancellation(t *testing.T) {
	s, n := wakeFixture(t)
	ctx := t.Context()
	cancel, done := startRequest(t, s, "shell")
	queued(t, s, 1)
	if _, err := s.Action(ctx, "owner", false, "start", "c", ""); err != nil {
		t.Fatal(err)
	}
	cancel()
	finishRequest(t, done, context.Canceled)
	if err := s.change(ctx, func(st *spec.State) error { delete(st.Holds, "order"); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.sync(ctx, "c"); err != nil {
		t.Fatal(err)
	}
	if n.launches != 1 || n.commands != 0 {
		t.Fatal("explicit start was canceled or shell command was dispatched")
	}
}

func TestReadOnlyWorkspaceDoesNotWake(t *testing.T) {
	s, n := wakeFixture(t)
	ctx := t.Context()
	for _, state := range []string{"idle", "manual", "retained"} {
		if err := s.change(ctx, func(st *spec.State) error {
			c := st.Containers["c"]
			c.ManualStop = state == "manual"
			if state == "retained" {
				c.Grant = "retained"
				c.RetainUntil = time.Now().Add(time.Hour).UnixMilli()
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		refs, err := s.References(ctx, "owner")
		if err != nil || len(refs) != 1 || refs[0].ReadOnly != (state != "idle") || refs[0].Unavailable {
			t.Fatalf("%s references %v, %v", state, refs, err)
		}
		if _, err := s.call(ctx, "owner", "c", false, node.Request{Op: "read"}, nil); err != nil {
			t.Fatal(err)
		}
		if state != "idle" {
			want := stopped
			if state == "retained" {
				want = readOnly
			}
			if _, err := s.call(ctx, "owner", "c", true, node.Request{Op: "write"}, nil); !errors.Is(err, want) {
				t.Fatalf("write to %s returned %v", state, err)
			}
		}
	}
	if n.reads != 3 || n.launches+n.writes != 0 {
		t.Fatal("offline read unexpectedly activated the workspace")
	}
}

func TestBatchedUsageRejectsStaleSamples(t *testing.T) {
	s, n := wakeFixture(t)
	st, err := s.ctl.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c := st.Containers["c"]
	c.Status, c.Desired, c.RunID = "running", "running", "first"
	v := s.observedVersion(&st, c, n)
	s.observed.Store(c.ID, v)
	poll := func(at int64) {
		t.Helper()
		n.usage = spec.Usage{At: at, MemoryBytes: at * 100}
		if !s.sample(t.Context(), &st, c) {
			t.Fatal("poll failed")
		}
	}
	poll(1)
	poll(2)
	if c.Usage.At != 0 {
		t.Fatal("poll changed scheduling snapshot")
	}
	s.mergeUsage(&st)
	if c.Usage.MemoryBytes != 200 || n.launches != 0 {
		t.Fatal("missing latest sample or unexpected start")
	}
	poll(3)
	c.RunID = "second"
	s.mergeUsage(&st)
	c.RunID = "first"
	poll(4)
	c.GrantVersion++
	s.mergeUsage(&st)
	if c.Usage.At != 2 {
		t.Fatal("accepted a previous run or grant")
	}
}

func TestContainerWaitExpiresWithoutAnotherWrite(t *testing.T) {
	s, _ := wakeFixture(t)
	_, done := startRequest(t, s, "shell")
	queued(t, s, 1)
	if err := s.change(t.Context(), func(st *spec.State) error {
		st.Containers["c"].ValidUntil = time.Now().Add(100 * time.Millisecond).UnixMilli()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	finishRequest(t, done, readOnly)
}
