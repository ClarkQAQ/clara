package server

import (
	"context"
	"fmt"
	"net"
	"slices"
	"testing"
	"time"

	v1 "clara/internal/rpc/cloud/v1"
	agent "clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	device "clara/internal/selected/devices/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/appwire"
	corefs "clara/pkg/tool/fs"
	"connectrpc.com/connect"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func serveStatusFixture(ctx context.Context, conn *websocket.Conn) {
	const sample = "clara.status.os=linux\nclara.status.arch=arm64\nclara.status.hostname=test\nclara.status.volume=/\n" +
		"clara.status.cpus=8\nclara.status.memory_bytes=100\nclara.status.disk_bytes=200\nclara.status.cpu_percent=0\n" +
		"clara.status.memory_available=50\nclara.status.disk_used=150\nclara.status.load_1=1.25\n"
	for {
		var req appwire.DesktopRequest
		if wsjson.Read(ctx, conn, &req) != nil {
			return
		}
		reply := appwire.DesktopResponse{ID: req.ID}
		switch req.Method {
		case "state":
			continue
		case "stat":
			reply.Entry = &corefs.Entry{Path: req.Path}
		case "exec":
			if wsjson.Write(ctx, conn, appwire.DesktopResponse{ID: req.ID, More: true, Data: []byte(sample)}) != nil {
				return
			}
			reply.Offset = int64(len(sample))
		}
		if wsjson.Write(ctx, conn, reply) != nil {
			return
		}
	}
}

func TestDeviceStatusRPC(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		f := adminDeviceFixture(t, db)
		app, admin, owner := f.app, f.token["one"], f.token["two"]
		agents := agent.New(db, app.Blobs, app.Devices, nil, 1, app.Log)
		app.Agents = agents.Services
		const id = agenttest.DesktopFixtureID
		login := db.Session.Create().SetID("desktop-session").SetAccountID("two").SetDesktop(true).
			SetClientID(id).SetDeviceName("Laptop").SetPlatform("linux").SaveX(ctx)
		conn := agenttest.DesktopSocket(t, agents, login)
		go serveStatusFixture(ctx, conn)
		req := &v1.GetDeviceStatusRequest{Kind: "desktop", Id: id}
		other := &v1.AdminGetDeviceStatusRequest{AccountId: "two", Kind: "desktop", Id: id}
		if _, err := app.endpoints().GetDeviceStatus(ctx, preferenceRequest(req, admin)); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("wrong account: %v", err)
		}
		if _, err := app.endpoints().GetDeviceStatus(ctx, preferenceRequest(&v1.GetDeviceStatusRequest{Kind: "container", Id: id}, owner)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("invalid kind: %v", err)
		}
		if _, err := app.endpoints().AdminGetDeviceStatus(ctx, preferenceRequest(other, owner)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("admin required: %v", err)
		}
		read := func() *v1.GetDeviceStatusResponse {
			t.Helper()
			response, err := app.endpoints().GetDeviceStatus(ctx, preferenceRequest(req, owner))
			if err != nil {
				t.Fatal(err)
			}
			return response.Msg
		}
		if before := read(); before.Connection.CheckedAt != 0 || before.Reason != "device_status_pending" || before.Usage != nil {
			t.Fatalf("RPC should not initiate a device command: %v", before)
		}
		check, err := app.Devices.CollectStatus(ctx, "two", "desktop", id)
		if err != nil {
			t.Fatal(err)
		}
		online := read()
		if online.Connection.CheckedAt == 0 || online.Connection.CheckedAt != check.CheckedAt || online.SampledAt != check.CheckedAt {
			t.Fatalf("RPC did not reuse the check: %v", online)
		}
		if online.Connection.State != "online" || !online.Connection.Enabled || online.Connection.Name != "Laptop" || online.Connection.LastSeenAt == 0 ||
			online.Spec.GetHostname() != "test" || online.Spec.Cpus != 8 || online.SpecSampledAt == 0 || online.SampledAt == 0 ||
			online.Usage == nil || online.Usage.CpuPercent == nil || online.Usage.GetCpuPercent() != 0 || online.Usage.GetLoad_1() != 1.25 ||
			online.Usage.GetMemoryPercent() != 50 || online.Usage.GetDiskPercent() != 75 || online.Reason != "" {
			t.Fatalf("online status: %v", online)
		}

		// Cross the SQL lookup batch boundary, including hidden conversations.
		const count = 201
		files, closeFiles, err := app.Devices.DesktopFiles(ctx, "two", id)
		if err != nil {
			t.Fatal(err)
		}
		defer closeFiles()
		for i := range count {
			chat := fmt.Sprintf("chat-%03d", i)
			db.Conversation.Create().SetID(chat).SetAccountID("two").SetTitle("Title " + chat).SetKind("ordinary").
				SetUpdatedAt(1).SetLocked(i == 0).SetTemporary(i == 1).ExecX(ctx)
			run, release := app.Devices.TrackActivity(ctx, "two", chat, "turn-"+chat)
			t.Cleanup(release)
			tool := device.WithToolWorkspace(run, "device://"+id+"/"+chat)
			if _, err := files.Stat(tool, "/file"); err != nil {
				t.Fatal(err)
			}
		}
		db.HostedTerminal.Create().SetID("linked").SetAccountID("two").SetConversationID("chat-002").
			SetScheme("device").SetAlias(id).SetNumber(1).SetName("work").SetStatus("running").ExecX(ctx)
		db.HostedTerminal.Create().SetID("pending").SetAccountID("two").
			SetScheme("device").SetAlias(id).SetNumber(2).SetName("").SetStatus("closing").ExecX(ctx)
		activity := read().Activity
		if activity.RunningCount != count || activity.TerminalCount != 1 || len(activity.Conversations) != count {
			t.Fatalf("owner activity: %+v", activity)
		}
		for i, item := range activity.Conversations {
			chat := fmt.Sprintf("chat-%03d", i)
			if item.Id != chat || item.Locked != (i == 0) || item.Temporary != (i == 1) {
				t.Fatalf("conversation %d: %v", i, item)
			}
			if i < 2 {
				if item.Title != "" || len(item.Directories) != 0 {
					t.Fatalf("private details: %v", item)
				}
			} else if item.Title != "Title "+chat || !slices.Equal(item.Directories, []string{"/" + chat}) {
				t.Fatalf("wrong conversation: %v", item)
			}
		}
		foreign, err := app.endpoints().AdminGetDeviceStatus(ctx, preferenceRequest(other, admin))
		if err != nil || foreign.Msg.Activity.RunningCount != count || foreign.Msg.Activity.TerminalCount != 1 || len(foreign.Msg.Activity.Conversations) != 0 || foreign.Msg.Connection.CheckedAt != check.CheckedAt {
			t.Fatalf("admin activity: %v %v", foreign, err)
		}
		if err := app.Devices.SetDesktopEnabled(ctx, "two", id, false); err != nil {
			t.Fatal(err)
		}
		paused := read()
		if paused.Connection.State != "online" || paused.Connection.Enabled || paused.Reason != device.DesktopPaused || paused.Usage != nil || paused.SampledAt != 0 {
			t.Fatalf("paused status: %v", paused)
		}
		if err := app.Devices.SetDesktopEnabled(ctx, "two", id, true); err != nil {
			t.Fatal(err)
		}
		conn.CloseNow()
		for app.Devices.DesktopReady("two", id, login.ID) {
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			time.Sleep(time.Millisecond)
		}
		offline := read()
		if offline.Connection.State != "offline" || offline.Reason != "device_offline" || offline.Spec.GetHostname() != "test" ||
			offline.SpecSampledAt != paused.SpecSampledAt || offline.Usage != nil || offline.SampledAt != 0 {
			t.Fatalf("offline status: %v", offline)
		}
		db.Account.UpdateOneID("two").SetDisabled(true).ExecX(ctx)
		if _, err := app.endpoints().AdminGetDeviceStatus(ctx, preferenceRequest(other, admin)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("disabled account: %v", err)
		}
	})
}

func TestSSHStatusList(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := adminDeviceFixture(t, db)
		app, owner := f.app, f.token["two"]
		app.Devices.SetSSHEnabled(true)
		defer app.Devices.SetSSHEnabled(false)
		listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := listener.Addr().String()
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
		if err := app.Devices.Put(ctx, device.Config{AccountID: "two", Alias: "test", Address: address, Username: "demo", Enabled: true}); err != nil {
			t.Fatal(err)
		}
		// A previous SFTP test on the same host succeeded.
		db.Device.Update().SetConnected(true).SetCheckedAt(17).SetLastSeenAt(17).ExecX(ctx)
		before := f.adminDevices(t, "two").Devices[0]
		if before.Status.GetState() != "unknown" || before.Status.CheckedAt != 0 || !before.Connected {
			t.Fatalf("before first check: %v", before)
		}
		check, err := app.Devices.CollectStatus(ctx, "two", "ssh", "test")
		if err != nil || check.State != "offline" || check.CheckedAt == 0 {
			t.Fatalf("offline: %+v %v", check, err)
		}
		list, err := app.endpoints().ListDevices(ctx, preferenceRequest(&v1.ListDevicesRequest{}, owner))
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range []*v1.Device{list.Msg.Devices[0], f.adminDevices(t, "two").Devices[0]} {
			if item.Status.GetState() != "offline" || item.Status.CheckedAt != check.CheckedAt || item.Status.LastSeenAt != 17 ||
				!item.Connected || item.CheckedAt != 17 || item.ProbeFailure != "" {
				t.Fatalf("automatic status and manual probe: %v", item)
			}
		}
		db.Account.UpdateOneID("two").SetDisabled(true).ExecX(ctx)
		if disabled := f.adminDevices(t, "two").Devices[0].Status; disabled.Enabled || disabled.State != "unknown" {
			t.Fatalf("disabled account: %v", disabled)
		}
	})
}
