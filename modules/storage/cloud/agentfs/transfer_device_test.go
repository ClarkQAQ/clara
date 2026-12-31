package agentfs

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/selected/devices/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/desktopfixture"
	"clara/pkg/appwire"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func transferPeer(t *testing.T, ctx context.Context, service *device.Service, hello appwire.DesktopHello) *websocket.Conn {
	t.Helper()
	login := service.DB.Session.Create().SetID("login").SetAccountID("one").SetDesktop(true).
		SetClientID("legacy").SetDeviceName("Legacy").SetPlatform("linux").SaveX(ctx)
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		service.ServeDesktop(r.Context(), login, conn, func(context.Context) error { return nil })
	}))
	t.Cleanup(server.Close)
	//nolint:bodyclose // websocket.Dial owns the handshake body, including on failure.
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = conn.CloseNow()
		<-done
	})
	if err := wsjson.Write(ctx, conn, hello); err != nil {
		t.Fatal(err)
	}
	var state appwire.DesktopRequest
	if err := wsjson.Read(ctx, conn, &state); err != nil || state.Method != "state" || !state.Enabled {
		t.Fatalf("handshake: %+v, %v", state, err)
	}
	for !service.DesktopReady("one", "legacy", login.ID) {
		if err := ctx.Err(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	return conn
}

func legacyTransferPeer(t *testing.T, ctx context.Context, service *device.Service, canPublish bool) *atomic.Int32 {
	t.Helper()
	conn := transferPeer(t, ctx, service, appwire.DesktopHello{Home: "/home", FileTransfers: canPublish})
	var requests atomic.Int32
	peerDone := make(chan struct{})
	go func() {
		defer close(peerDone)
		for {
			var request appwire.DesktopRequest
			if wsjson.Read(ctx, conn, &request) != nil {
				return
			}
			requests.Add(1)
			response := appwire.DesktopResponse{ID: request.ID}
			switch request.Method {
			case "stat":
				response.Entry = &corefs.Entry{Path: request.Path, Name: "source", Size: 3, Mode: 0600}
			case "read":
				response.Data = []byte("new")
			default:
				response.Code = errs.CodeUnsupported
				t.Errorf("unexpected request: %s", request.Method)
			}
			if wsjson.Write(ctx, conn, response) != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { <-peerDone })
	return &requests
}

func TestLegacyDeviceTransferPreflight(t *testing.T) {
	t.Run("legacy", func(t *testing.T) { testLegacyDeviceTransfer(t, false) })
	t.Run("without verified removal", func(t *testing.T) { testLegacyDeviceTransfer(t, true) })
}

func testLegacyDeviceTransfer(t *testing.T, canPublish bool) {
	store, _, db := workspaceStoreWithDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	service := &device.Service{DB: db}
	requests := legacyTransferPeer(t, ctx, service, canPublish)
	if err := store.Write(ctx, "one", "/existing", []byte("old"), 0600, false, false); err != nil {
		t.Fatal(err)
	}
	files := corefs.New(Files{Store: store, Devices: service, Account: "one", RemoteAllowed: true, Cwd: DefaultCwd})
	const src, dst = "device://legacy/source", "local:///mnt/existing"
	for _, tc := range []struct {
		from, to        corefs.Path
		move, supported bool
	}{
		{src, dst, true, false},
		{src, "device://other/source", true, false},
		{dst, src, true, canPublish},
		{dst, src, false, canPublish},
		{src, "device://legacy/other", true, canPublish},
	} {
		// Supported targets reach the existing file check. Unsupported
		// operations must fail before sending even a stat request.
		before := requests.Load()
		err := files.Transfer(ctx, tc.from, tc.to, corefs.TransferOptions{Move: tc.move, Overwrite: !tc.supported})
		if tc.supported {
			if !errs.IsCode(err, errs.CodeConflict) || requests.Load() == before {
				t.Fatalf("blocked supported operation %+v: %v", tc, err)
			}
		} else if !errs.IsCode(err, errs.CodeUnsupported) || requests.Load() != before {
			t.Fatalf("%+v sent %d requests: %v", tc, requests.Load()-before, err)
		}
	}
	if data, err := store.Read(ctx, "one", "/existing"); err != nil || string(data) != "old" {
		t.Fatalf("existing target changed: %q, %v", data, err)
	}
	if err := files.Copy(ctx, src, "local:///mnt/copied"); err != nil {
		t.Fatal(err)
	}
	if data, err := store.Read(ctx, "one", "/copied"); err != nil || string(data) != "new" {
		t.Fatalf("copy from legacy source: %q, %v", data, err)
	}
}

func TestDeviceVerifiedRemoval(t *testing.T) {
	blobs, _, db := workspaceStoreWithDB(t)
	service := &device.Service{DB: db}
	home, root := desktopfixture.Home(t)
	desktopfixture.Connect(t, service, "one", "desktop")
	files := Files{Store: blobs, Devices: service, Account: "one", RemoteAllowed: true, Cwd: DefaultCwd}
	native := filepath.Join(home, "source")
	if err := os.WriteFile(native, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	name := corefs.Path((&url.URL{Scheme: "device", Host: "desktop", Path: root + "/source"}).String())
	entry, err := files.Stat(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	ctx, changed := store.TrackCommittedChanges(t.Context())
	expected := corefs.Removal{Size: entry.Size, Mode: entry.Mode, ModTime: entry.ModTime, Digest: sha256.Sum256([]byte("old"))}
	if err := files.RemoveVerified(ctx, name, expected); !errs.IsCode(err, errs.CodeConflict) || changed.Load() {
		t.Fatalf("stale digest: changed=%v, err=%v", changed.Load(), err)
	}
	expected.Digest = sha256.Sum256([]byte("new"))
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := files.RemoveVerified(cancelled, name, expected); !errors.Is(err, context.Canceled) || changed.Load() {
		t.Fatalf("cancelled: changed=%v, err=%v", changed.Load(), err)
	}
	if data, err := os.ReadFile(native); err != nil || string(data) != "new" {
		t.Fatalf("original changed: %q, %v", data, err)
	}
	if err := files.RemoveVerified(ctx, name, expected); err != nil || !changed.Load() {
		t.Fatalf("matching source: changed=%v, err=%v", changed.Load(), err)
	}
	if _, err := os.Stat(native); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source not removed: %v", err)
	}
}

func TestDeviceVerifiedRemovalUnconfirmed(t *testing.T) {
	blobs, _, db := workspaceStoreWithDB(t)
	service := &device.Service{DB: db}
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	conn := transferPeer(t, ctx, service, appwire.DesktopHello{Home: "/home", FileTransfers: true, VerifiedRemoval: true})
	files := Files{Store: blobs, Devices: service, Account: "one", RemoteAllowed: true, Cwd: DefaultCwd}
	expected := corefs.Removal{Mode: 0600, Size: 3, Digest: sha256.Sum256([]byte("new"))}
	for _, cancelAfterSend := range []bool{false, true} {
		call, cancel := context.WithCancel(ctx)
		call, changed := store.TrackCommittedChanges(call)
		call, monitor := device.MonitorDesktops(call, nil)
		var pending bool
		monitor.OnMutation = func(_ context.Context, active bool) error {
			pending = active
			return nil
		}
		done := make(chan error, 1)
		go func() { done <- files.RemoveVerified(call, "device://legacy/source", expected) }()
		var req appwire.DesktopRequest
		if err := wsjson.Read(ctx, conn, &req); err != nil || req.Method != "remove.verified" || req.Path != "/source" || req.Expected == nil || *req.Expected != expected {
			cancel()
			t.Fatalf("verified removal: %+v, %v", req, err)
		}
		if cancelAfterSend {
			cancel()
			var frame appwire.DesktopRequest
			if err := wsjson.Read(ctx, conn, &frame); err != nil || frame.Method != "cancel" || frame.ID != req.ID {
				t.Fatalf("cancel frame: %+v, %v", frame, err)
			}
		} else if err := wsjson.Write(ctx, conn, appwire.DesktopResponse{ID: req.ID, Code: errs.CodeConflict, Error: "unconfirmed recovery", OutcomeUnknown: true}); err != nil {
			cancel()
			t.Fatal(err)
		}
		err := <-done
		cancel()
		if !errors.Is(err, corefs.ErrOutcomeUnknown) || monitor.Failure().Reason != device.DesktopOutcomeUnknown || !pending || changed.Load() {
			t.Fatalf("cancel=%v, failure=%+v, pending=%v, changed=%v, err=%v", cancelAfterSend, monitor.Failure(), pending, changed.Load(), err)
		}
	}
}
