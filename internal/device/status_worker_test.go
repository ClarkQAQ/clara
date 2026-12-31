package device

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"runtime"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/testutil"
	"clara/pkg/appwire"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func statusDesktop(t *testing.T, ctx context.Context, s *Service, login *ent.Session) (*websocket.Conn, <-chan struct{}) {
	t.Helper()
	cloud, peer := desktopSockets(t, nil)
	done := make(chan struct{})
	t.Cleanup(func() {
		_ = peer.CloseNow()
		<-done
	})
	go func() {
		defer close(done)
		defer cloud.CloseNow()
		s.ServeDesktop(ctx, login, cloud, func(context.Context) error { return nil })
	}()
	if err := wsjson.Write(ctx, peer, appwire.DesktopHello{Home: "/home/me", OutputChunks: true}); err != nil {
		t.Fatal(err)
	}
	var req appwire.DesktopRequest
	if err := wsjson.Read(ctx, peer, &req); err != nil || req.Method != "state" {
		t.Fatalf("initial state: %+v %v", req, err)
	}
	return peer, done
}

func TestRunStatusMonitor(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := testutil.Account(ctx, db, "one", "one@test.local"); err != nil {
		t.Fatal(err)
	}
	s := &Service{DB: db}
	worker, stop := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		s.RunStatusMonitor(worker, slog.New(slog.DiscardHandler))
	}()
	defer func() {
		stop()
		<-stopped
	}()
	login := db.Session.Create().SetID("login").SetDesktop(true).SetAccountID("one").
		SetClientID("work").SetDeviceName("Work").SetPlatform("linux").SaveX(ctx)
	peer, _ := statusDesktop(t, ctx, s, login)
	var req appwire.DesktopRequest
	if err := wsjson.Read(ctx, peer, &req); err != nil || req.Method != "exec" || req.Command != statusCommand("linux") {
		t.Fatalf("initial check: %+v %v", req, err)
	}
	if err := wsjson.Write(ctx, peer, appwire.DesktopResponse{ID: req.ID, Data: []byte(statusOutput), More: true}); err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Write(ctx, peer, appwire.DesktopResponse{ID: req.ID, Offset: int64(len(statusOutput))}); err != nil {
		t.Fatal(err)
	}
	for db.DesktopDevice.Query().OnlyX(ctx).StatusCheckedAt == 0 {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	stop()
	<-stopped
	got, err := s.Status(ctx, "one", "desktop", "work")
	if err != nil || got.State != "online" || got.Reason != "" || got.Spec == nil || got.Spec.Hostname != "dev" ||
		got.Usage == nil || got.Usage.CPUPercent == nil || *got.Usage.CPUPercent != 0 {
		t.Fatalf("saved check: %+v %v", got, err)
	}
}

func TestStatusTargets(t *testing.T) {
	ctx := t.Context()
	db, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Service{DB: db}
	s.desktops.links = make(map[desktopKey]*desktopLink)
	add := func(owner, id string, enabled bool) {
		login := db.Session.Create().SetID(owner + id).SetAccountID(owner).SetClientID(id).SetDesktop(true).SaveX(ctx)
		s.desktops.links[desktopKey{owner, id}] = &desktopLink{ctx: ctx, session: login.ID, enabled: enabled}
	}
	for _, owner := range []string{"one", "two", "disabled"} {
		if err := testutil.Account(ctx, db, owner, owner+"@test.local"); err != nil {
			t.Fatal(err)
		}
		db.Device.Create().SetAccountID(owner).SetAlias("work").SetAddress("work:22").SetUsername("user").
			SetFingerprint("").SetKeyID("key").SetEnabled(true).ExecX(ctx)
		add(owner, "work", true)
	}
	db.Account.UpdateOneID("disabled").SetDisabled(true).ExecX(ctx)
	db.Device.Create().SetAccountID("one").SetAlias("paused").SetAddress("paused:22").SetUsername("user").
		SetFingerprint("").SetKeyID("key").SetEnabled(false).ExecX(ctx)
	db.Device.Create().SetAccountID("one").SetAlias("unconfigured").SetAddress("work:22").SetUsername("user").
		SetFingerprint("").SetEnabled(true).ExecX(ctx)
	add("one", "paused", false)
	add("one", "gone", true)
	db.Session.DeleteOneID("onegone").ExecX(ctx)
	add("one", "offline", true)
	delete(s.desktops.links, desktopKey{"one", "offline"})
	const extra = 201
	for i := range extra {
		add("one", fmt.Sprintf("mac-%d", i), true)
	}
	read := func(want int) map[statusTarget]statusSource {
		t.Helper()
		got, err := s.statusTargets(ctx)
		if err != nil || len(got) != want {
			t.Fatalf("found %d targets, want %d: %v", len(got), want, err)
		}
		return got
	}
	read(extra + 2)
	s.SetSSHEnabled(true)
	defer s.SetSSHEnabled(false)
	first := read(extra + 4)
	for _, owner := range []string{"one", "two"} {
		if first[statusTarget{owner, "desktop", "work"}].link == nil || first[statusTarget{owner, "ssh", "work"}].ssh == nil {
			t.Fatalf("missing device for %s", owner)
		}
	}
	s.SetSSHEnabled(false)
	s.SetSSHEnabled(true)
	next := read(extra + 4)
	key := statusTarget{"one", "ssh", "work"}
	if first[key] == next[key] {
		t.Fatal("re-enabled SSH reused its previous collection source")
	}
}

func TestStatusMonitor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var monitor statusMonitor
		slow := statusTarget{"one", "ssh", "work"}
		fast := statusTarget{"two", "ssh", "work"}
		targets := map[statusTarget]statusSource{slow: {id: 1}, fast: {id: 2}}
		discover := func(context.Context) (map[statusTarget]statusSource, error) { return maps.Clone(targets), nil }
		changes := make(chan struct{}, 1)
		var slowCalls, fastCalls atomic.Int32
		release := make(chan struct{})
		collect := func(task context.Context, owner, kind, id string) (Status, error) {
			if owner == slow.owner {
				first := slowCalls.Add(1) == 1
				<-task.Done()
				if first {
					select {
					case <-release:
					case <-ctx.Done():
					}
				}
				return Status{}, task.Err()
			}
			fastCalls.Add(1)
			time.Sleep(time.Second)
			return Status{}, errors.New("save failed")
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			monitor.run(ctx, slog.New(slog.DiscardHandler), changes, discover, collect)
		}()
		check := func(wantSlow, wantFast int32) {
			t.Helper()
			synctest.Wait()
			if slowCalls.Load() != wantSlow || fastCalls.Load() != wantFast {
				t.Fatalf("got %d slow and %d fast samples, want %d and %d", slowCalls.Load(), fastCalls.Load(), wantSlow, wantFast)
			}
		}
		check(1, 1)
		monitor.wake()
		monitor.wake()
		time.Sleep(statusInterval)
		check(1, 1)
		time.Sleep(time.Second)
		check(1, 2)
		targets[slow] = statusSource{id: 1, revision: 2}
		monitor.wake()
		check(1, 2)
		close(release)
		check(2, 2)
		delete(targets, fast)
		monitor.wake()
		check(2, 2)
		time.Sleep(2 * statusInterval)
		check(2, 2)
		// Account access can change outside the device service.
		targets[fast] = statusSource{id: 2}
		time.Sleep(statusInterval)
		check(2, 2)
		changes <- struct{}{}
		check(2, 3)
		cancel()
		<-done
	})
}

func TestStatusMonitorConcurrentChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var monitor statusMonitor
		targets := make(map[statusTarget]statusSource)
		slots := max(2, runtime.GOMAXPROCS(0))
		for i := range slots + 3 {
			targets[statusTarget{"one", "desktop", fmt.Sprint(i)}] = statusSource{}
		}
		discover := func(context.Context) (map[statusTarget]statusSource, error) { return targets, nil }
		var started atomic.Int32
		release := make(chan struct{})
		collect := func(task context.Context, owner, kind, id string) (Status, error) {
			started.Add(1)
			select {
			case <-release:
			case <-task.Done():
			}
			return Status{}, nil
		}
		go monitor.run(ctx, slog.New(slog.DiscardHandler), nil, discover, collect)
		synctest.Wait()
		if int(started.Load()) != slots {
			t.Fatalf("initial checks: %d, want %d", started.Load(), slots)
		}
		close(release)
		synctest.Wait()
		if int(started.Load()) != len(targets) {
			t.Fatalf("checked %d of %d targets", started.Load(), len(targets))
		}
	})
}
