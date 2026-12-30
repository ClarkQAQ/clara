package device

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/testutil"
	"clara/pkg/appwire"
	"clara/pkg/appwire/desktop"
	"clara/pkg/tool/shell"
	"github.com/coder/websocket/wsjson"
)

const statusOutput = "login: do not display\r\n" +
	"clara.status.os=linux\nclara.status.arch=x86_64\nclara.status.hostname=dev\n" +
	"clara.status.volume=/mnt/user data\nclara.status.cpus=12\n" +
	"clara.status.memory_bytes=1024\nclara.status.memory_available=256\n" +
	"clara.status.disk_bytes=4096\nclara.status.disk_used=1024\n" +
	"clara.status.cpu_percent=0\nclara.status.load_1=1.25\r\n"

func TestStatusReadings(t *testing.T) {
	var d Status
	data := d.sample(statusOutput, 12, "")
	u := d.Usage
	if d.Reason != "" || len(d.Missing) != 0 || d.Spec == nil || d.Spec.Volume != "/mnt/user data" ||
		u == nil || *u.CPUPercent != 0 || *u.MemoryPercent != 75 || *u.DiskPercent != 25 || *u.Load1 != 1.25 {
		t.Fatalf("sample: %+v %+v", d, u)
	}
	if strings.Contains(string(data), "login:") || strings.Contains(string(data), "Percent") {
		t.Fatalf("saved transient fields: %s", data)
	}
	var partial Status
	partial.restore(data, 12, "")
	fresh := partial.sample("clara.status.os=linux\nclara.status.memory_available=0\nclara.status.cpu_percent=49.5\n", 13, "")
	if fresh != nil || partial.SpecSampledAt != 12 || partial.SampledAt != 13 || partial.Spec.Hostname != "dev" ||
		partial.Reason != "device_status_partial" || partial.Missing["memory_percent"] == "" ||
		partial.Usage.MemoryPercent != nil || *partial.Usage.CPUPercent != 49.5 {
		t.Fatalf("partial: %+v %+v", partial, partial.Usage)
	}
	var windows Status
	withoutLoad, _, _ := strings.Cut(statusOutput, "clara.status.load_1")
	windows.sample(strings.Replace(withoutLoad, "linux", "windows", 1), 14, "")
	if windows.Reason != "" || windows.Usage.Load1 != nil || windows.Missing["load_1"] != statusUnsupported {
		t.Fatalf("windows: %+v", windows)
	}
	_, invalid := parseStatus("clara.status.cpu_percent=NaN\nclara.status.load_1=Inf\n" +
		"clara.status.memory_bytes=1\nclara.status.memory_available=2\n" +
		"clara.status.disk_bytes=18446744073709551616\nclara.status.disk_used=0\n")
	if invalid != (StatusUsage{}) {
		t.Fatalf("invalid readings: %+v", invalid)
	}
}

func TestDesktopStatus(t *testing.T) {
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
	login := db.Session.Create().SetID("login").SetDesktop(true).SetAccountID("one").
		SetClientID("work").SetDeviceName("Work").SetPlatform("linux").SaveX(ctx)
	peer, done := statusDesktop(t, ctx, s, login)
	var req appwire.DesktopRequest
	s.desktops.changes.Lock()
	link := s.desktops.lookup(desktopKey{login.AccountID, login.ClientID})
	s.desktops.changes.Unlock()
	if link == nil || link.session != login.ID {
		t.Fatal("desktop registration did not publish the current login")
	}
	if d, err := s.Status(ctx, "one", "desktop", "work"); err != nil || d.State != "online" || d.Usage != nil || d.Reason != "device_status_pending" {
		t.Fatalf("before sampling: %+v %v", d, err)
	}
	result := make(chan Status, 1)
	go func() {
		status, err := s.CollectStatus(ctx, "one", "desktop", "work")
		if err != nil {
			t.Error(err)
		}
		result <- status
	}()
	if err := wsjson.Read(ctx, peer, &req); err != nil || req.Method != "exec" || !req.OutputChunks ||
		req.Path != "/home/me" || req.Command != statusCommand("linux") || req.Timeout != s.Settings.Limits().HTTPTimeout {
		t.Fatalf("status command: %+v %v", req, err)
	}
	answer := appwire.DesktopResponse{ID: req.ID}
	emit := func(frame appwire.DesktopResponse) error { return wsjson.Write(ctx, peer, frame) }
	if err := desktop.EmitOutput(req.ID, &answer, []byte(statusOutput), emit); err != nil {
		t.Fatal(err)
	}
	if err := emit(answer); err != nil {
		t.Fatal(err)
	}
	current := <-result
	if current.State != "online" || current.Reason != "" || current.SpecSampledAt == 0 || current.Usage == nil {
		t.Fatalf("online: %+v", current)
	}
	cached, err := s.Status(ctx, "one", "desktop", "work")
	if err != nil || cached.CheckedAt != current.SampledAt || cached.Usage == nil || *cached.Usage.CPUPercent != 0 {
		t.Fatalf("snapshot: %+v %v", cached, err)
	}
	db.DesktopDevice.Update().SetStatusCheckedAt(time.Now().Add(-2 * statusInterval).UnixMilli()).ExecX(ctx)
	stale, err := s.Status(ctx, "one", "desktop", "work")
	if err != nil || stale.State != "online" || stale.Reason != "device_status_stale" || stale.Usage != nil || stale.SampledAt != 0 || *stale.Spec != *current.Spec {
		t.Fatalf("stale: %+v %v", stale, err)
	}
	_ = peer.CloseNow()
	<-done
	offline, err := s.Status(ctx, "one", "desktop", "work")
	if err != nil || offline.Reason != "device_offline" || offline.Usage != nil || offline.SampledAt != 0 ||
		offline.SpecSampledAt != current.SpecSampledAt || *offline.Spec != *current.Spec {
		t.Fatalf("disconnected: %+v %v", offline, err)
	}
	if _, err := s.Status(ctx, "other", "desktop", "work"); !ent.IsNotFound(err) {
		t.Fatalf("wrong account: %v", err)
	}
	db.Session.DeleteOne(login).ExecX(ctx)
	db.Session.Create().SetID("new").SetDesktop(true).SetAccountID("one").SetClientID("work").SetPlatform("windows").ExecX(ctx)
	replaced, err := s.Status(ctx, "one", "desktop", "work")
	if err != nil || replaced.SpecSampledAt != 0 || *replaced.Spec != (StatusSpec{OS: "windows"}) {
		t.Fatalf("replacement: %+v %v", replaced, err)
	}
}

func TestStatusCancelDuringDesktopWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cloud, peer := desktopSockets(t, nil)
		defer cloud.CloseNow()
		defer peer.CloseNow()
		ctx, closeLink := context.WithCancel(t.Context())
		defer closeLink()
		link := &desktopLink{ctx: ctx, cancel: closeLink, conn: cloud, enabled: true,
			hello: appwire.DesktopHello{OutputChunks: true}, pending: make(map[uint64]*desktop.Reply),
			verify: func(context.Context) error { return nil }}
		var s Service
		s.desktops.links = map[desktopKey]*desktopLink{{"one", "work"}: link}
		query, cancel := context.WithCancel(context.WithValue(ctx, finishFrameKey{}, true))
		done := make(chan error, 1)
		go func() {
			_, err := s.DesktopCommand(query, "one", "work", shell.Spec{Command: statusCommand("linux")})
			done <- err
		}()
		// net.Pipe is waiting for a reader in the middle of the frame.
		synctest.Wait()
		cancel()
		synctest.Wait()
		var req, stop appwire.DesktopRequest
		if err := wsjson.Read(ctx, peer, &req); err != nil || req.Method != "exec" {
			t.Fatalf("unfinished frame: %v", err)
		}
		if err := wsjson.Read(ctx, peer, &stop); err != nil || stop.Method != "cancel" || stop.ID != req.ID {
			t.Fatalf("cancel: %+v %v", stop, err)
		}
		if err := <-done; !errors.Is(err, context.Canceled) || ctx.Err() != nil || len(link.pending) != 0 {
			t.Fatalf("after cancel: %v %v", err, ctx.Err())
		}
	})
}
