package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/db/entstore"
	"clara/internal/device"
	"clara/internal/deviceagent"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/secret"
	"clara/pkg/appwire"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/util/errs"
	"connectrpc.com/connect"
	"github.com/coder/websocket"
)

func TestDesktopDeviceRename(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *entstore.Store) {
		ctx := t.Context()
		f := adminDeviceFixture(t, db)
		seed := func(account, id, host string) {
			t.Helper()
			if err := db.Session.Create().SetID(account + "-" + id).SetAccountID(account).
				SetDesktop(true).SetClientID(id).SetDeviceName(host).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := db.DesktopDevice.Create().SetAccountID(account).SetDeviceID(id).SetName(host).SetLastSeenAt(1).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		seed("one", "shared", "Host")
		seed("two", "shared", "Host")
		seed("two", "other", "Laptop")
		rename := func(id, name string) error {
			_, err := f.app.RenameDesktopDevice(ctx, preferenceRequest(&v1.RenameDesktopDeviceRequest{Id: id, Name: name}, f.token["two"]))
			return err
		}
		name := strings.Repeat("机", 80)
		for _, id := range []string{"shared", "other"} {
			if err := rename(id, name); err != nil {
				t.Fatal(err)
			}
		}
		for _, invalid := range []string{"", " \t\n\u3000", name + "1"} {
			requireErrorDetail(t, rename("shared", invalid), "desktop_name_invalid")
		}
		rows, err := f.app.Devices.Desktops(ctx, "two")
		if err != nil || len(rows) != 2 || rows[0].Name != name || rows[1].Name != name || rows[0].ID != "other" || rows[1].ID != "shared" {
			t.Fatalf("duplicate display names: %v %v", rows, err)
		}
		rows, err = f.app.Devices.Desktops(ctx, "one")
		if err != nil || len(rows) != 1 || rows[0].Name != "Host" {
			t.Fatalf("same installation on another account: %v %v", rows, err)
		}
	})
}

func TestDesktopReverseConnection(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Setenv("SHELL", "/bin/sh")
	}
	forEachServerDatabase(t, func(t *testing.T, store *entstore.Store) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 8 << 20}
		fixture := newLibraryFixture(t, cfg, store, 10<<20)
		app := fixture.app
		box, err := secret.New(app.Auth.Config.SecretsConfigKey)
		if err != nil {
			t.Fatal(err)
		}
		app.Devices, err = device.New(store, box)
		if err != nil {
			t.Fatal(err)
		}
		site := httptest.NewServer(app.Handler(app.Auth.Config))
		defer site.Close()
		browser := fixture.token["one"]
		//nolint:bodyclose // websocket.Dial owns the handshake body, including on failure.
		conn, res, err := websocket.Dial(ctx, site.URL+"/api/desktop/connect?version=2", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + browser}}})
		if conn != nil {
			_ = conn.CloseNow()
		}
		if err == nil || res == nil || res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("browser upgrade = %v, %v", res, err)
		}
		for _, route := range []string{"call", "devices", "models/v1/responses", "models/v1/responses/compact"} {
			fixture.request(t, "one", http.MethodPost, "/api/desktop/"+route, nil, http.StatusNotFound)
		}
		home := t.TempDir()
		actions := make(chan deviceagent.Action, 1)
		status := make(chan deviceagent.Status, 16)
		start := func() func() {
			t.Helper()
			agent, err := deviceagent.Open(home)
			if err != nil {
				t.Fatal(err)
			}
			runCtx, stop := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() {
				done <- agent.Run(runCtx, actions, func(address string) error {
					return authorizeTestDesktop(runCtx, app, browser, site.URL, address)
				}, func(s deviceagent.Status) { status <- s })
			}()
			return sync.OnceFunc(func() {
				stop()
				if err := <-done; err != nil {
					t.Error(err)
				}
				if err := agent.Close(); err != nil {
					t.Error(err)
				}
			})
		}
		expect := func(state deviceagent.State) {
			t.Helper()
			select {
			case s := <-status:
				if s.State != state || s.Err != nil {
					t.Fatalf("device status %+v, want %v", s, state)
				}
			case <-ctx.Done():
				t.Fatalf("waiting for device status %v", state)
			}
		}
		stop := start()
		defer func() { stop() }()
		expect(deviceagent.SignedOut)
		actions <- deviceagent.Authorize
		expect(deviceagent.Authorizing)
		expect(deviceagent.Connecting)
		expect(deviceagent.Connected)
		list := func(actor string) []*v1.DesktopDevice {
			t.Helper()
			items, err := app.ListDevices(ctx, preferenceRequest(&v1.ListDevicesRequest{}, fixture.token[actor]))
			if err != nil {
				t.Fatal(err)
			}
			return items.Msg.DesktopDevices
		}
		await := func(online bool) *v1.DesktopDevice {
			t.Helper()
			for ctx.Err() == nil {
				rows := list("one")
				if len(rows) == 1 && rows[0].Online == online {
					return rows[0]
				}
				time.Sleep(10 * time.Millisecond)
			}
			t.Fatalf("waiting for desktop online=%t", online)
			return nil
		}
		d := await(true)
		if d.Id == "" || d.Name == "" || d.SessionId == "" || d.LastSeenAt == 0 || !d.Enabled || len(list("two")) != 0 {
			t.Fatalf("unexpected desktop %v", d)
		}
		change := func(actor string, on bool) error {
			_, err := app.SetDesktopDeviceEnabled(ctx, preferenceRequest(&v1.SetDesktopDeviceEnabledRequest{Id: d.Id, Enabled: on}, fixture.token[actor]))
			return err
		}
		if err := change("two", false); err == nil {
			t.Fatal("another account changed the connection")
		}
		rename := func(actor, name string) error {
			_, err := app.RenameDesktopDevice(ctx, preferenceRequest(&v1.RenameDesktopDeviceRequest{Id: d.Id, Name: name}, fixture.token[actor]))
			return err
		}
		if err := rename("two", "foreign"); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("another account's connection: %v", err)
		}
		if _, _, err := app.Devices.DesktopFiles("two", d.Id); err == nil {
			t.Fatal("another account accessed files")
		}
		root := filepath.ToSlash(t.TempDir())
		if runtime.GOOS == "windows" {
			// Directory listings must keep the drive spelling used by the caller.
			root = "/" + strings.ToLower(root[:1]) + root[1:]
		}
		files, closeFiles, err := app.Devices.DesktopFiles("one", d.Id)
		if err != nil {
			t.Fatal(err)
		}
		defer closeFiles()
		if err := rename("one", "  开发机\t  Mac  "); err != nil {
			t.Fatal(err)
		}
		if got := await(true); got.Name != "开发机 Mac" || got.Id != d.Id || got.SessionId != d.SessionId || !got.Enabled || got.LastSeenAt != d.LastSeenAt {
			t.Fatalf("renamed desktop: %v", got)
		}
		refs, err := app.SearchDevices(ctx, preferenceRequest(&v1.SearchDevicesRequest{Query: "开发机"}, browser))
		if err != nil || len(refs.Msg.Devices) != 1 || refs.Msg.Devices[0].Id != d.Id || refs.Msg.Devices[0].Name != "开发机 Mac" {
			t.Fatalf("renamed desktop reference: %v %v", refs, err)
		}
		checkDesktopFiles(t, ctx, files, corefs.Path(root))
		run := func(ctx context.Context, cmd string) (tool.CommandResult, error) {
			return app.Devices.DesktopCommand(ctx, "one", d.Id, tool.Spec{Command: cmd, Workdir: root, Timeout: time.Minute, MaxOutput: 64 << 10})
		}
		if result, err := run(ctx, "echo device-test"); err != nil || result.ExitCode != 0 || !strings.Contains(result.Output, "device-test") {
			t.Fatalf("device command %+v %v", result, err)
		}
		if runtime.GOOS != "windows" {
			command, abort := context.WithCancel(ctx)
			wait := make(chan error, 1)
			go func() { _, err := run(command, "echo $$ > pid && mv pid started && exec sleep 20"); wait <- err }()
			for ctx.Err() == nil {
				if _, err := os.Stat(filepath.Join(root, "started")); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			renameErr := rename("one", "Running")
			abort()
			if renameErr != nil {
				t.Fatal(renameErr)
			}
			if err := <-wait; !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled command = %v", err)
			}
			// The remote process must also stop before the connection is paused.
			check := `pid=$(cat started) || exit 1
for i in 1 2 3 4 5 6 7 8 9 10; do
  kill -0 "$pid" 2>/dev/null || exit 0
  sleep 0.1
done
exit 1`
			if result, err := run(ctx, check); err != nil || result.ExitCode != 0 {
				t.Fatalf("checking cancelled process: %+v, %v", result, err)
			}
		}
		if err := change("one", false); err != nil {
			t.Fatal(err)
		}
		expect(deviceagent.Paused)
		if _, err := files.Stat(ctx, corefs.Path(root)); err == nil {
			t.Fatal("paused file operations still available")
		}
		stop()
		if await(false).Enabled {
			t.Fatal("pause was lost on disconnect")
		}
		if err := rename("one", "Home"); err != nil {
			t.Fatal(err)
		}
		if got := await(false); got.Enabled || got.Name != "Home" {
			t.Fatalf("offline rename: %v", got)
		}
		stop = start()
		expect(deviceagent.Connecting)
		expect(deviceagent.Paused)
		if got := await(true); got.Enabled || got.Name != "Home" || got.SessionId != d.SessionId {
			t.Fatalf("reconnected desktop: %v", got)
		}
		if _, err := run(ctx, "echo blocked"); err == nil {
			t.Fatal("paused command allowed")
		}
		if err := change("one", true); err != nil {
			t.Fatal(err)
		}
		expect(deviceagent.Connected)
		if _, err := run(ctx, "echo resumed"); err != nil {
			t.Fatal(err)
		}
		if _, err := app.RevokeSession(ctx, preferenceRequest(&v1.RevokeSessionRequest{Id: d.SessionId}, browser)); err != nil {
			t.Fatal(err)
		}
		expect(deviceagent.SignedOut)
		if len(list("one")) != 0 {
			t.Fatal("revoked connection still listed")
		}
		if err := rename("one", "Revoked"); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("renaming a revoked connection: %v", err)
		}
		if _, err := run(ctx, "echo revoked"); err == nil {
			t.Fatal("revoked connection still available")
		}
		body, err := os.ReadFile(filepath.Join(home, "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		var state struct{ Token string }
		if json.Unmarshal(body, &state) != nil || state.Token != "" {
			t.Fatal("revoked credential still present")
		}
		actions <- deviceagent.Authorize
		expect(deviceagent.Authorizing)
		expect(deviceagent.Connecting)
		expect(deviceagent.Connected)
		if got := await(true); got.Id != d.Id || got.SessionId == d.SessionId || got.Name != "Home" {
			t.Fatalf("reauthorized desktop: %v", got)
		}
	})
}

func checkDesktopFiles(t *testing.T, ctx context.Context, files corefs.FS, root corefs.Path) {
	t.Helper()
	folder := root + "/nested"
	if err := files.MkdirAll(ctx, folder, 0755); err != nil {
		t.Fatal(err)
	}
	name := folder + "/large file.bin"
	data := bytes.Repeat([]byte{0x00, 0xff, 0x1c}, appwire.DesktopChunkSize+1)
	if _, err := files.WriteFile(ctx, name, data, corefs.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := files.WriteFile(ctx, name, nil, corefs.WriteOptions{}); !errs.IsCode(err, errs.CodeConflict) {
		t.Fatalf("overwrite conflict = %v", err)
	}
	if rows, err := files.ReadDir(ctx, folder); err != nil || len(rows) != 1 || rows[0].Path != name || rows[0].Size != int64(len(data)) {
		t.Fatalf("listing %v %v", rows, err)
	}
	if got, err := files.ReadAt(ctx, name, 2, appwire.DesktopChunkSize+1); err != nil || !bytes.Equal(got, data[2:appwire.DesktopChunkSize+3]) {
		t.Fatalf("read range %d %v", len(got), err)
	}
	if err := files.Rename(ctx, name, folder+"/moved"); err != nil {
		t.Fatal(err)
	}
	r, err := files.Open(ctx, folder+"/moved")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got, err := io.ReadAll(r); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read %d %v", len(got), err)
	}
	if err := files.Remove(ctx, folder, corefs.RemoveOptions{Recursive: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := files.Stat(ctx, folder); !errs.IsCode(err, errs.CodeNotFound) {
		t.Fatalf("removed file = %v", err)
	}
}

func authorizeTestDesktop(ctx context.Context, app *Server, browser, instance, address string) error {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	form := url.Values{"instance": {instance}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(request)
	if err != nil {
		return err
	}
	resp.Body.Close()
	target, err := resp.Location()
	if err != nil {
		return err
	}
	q := target.Query()
	code, err := app.Auth.AuthorizeDesktop(ctx, "Bearer "+browser, q.Get("redirect_uri"), q.Get("code_challenge"))
	if err != nil {
		return err
	}
	callback := q.Get("redirect_uri") + "?" + url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, callback, nil)
	if err != nil {
		return err
	}
	// The callback waits for the controller to complete the token exchange.
	go func() {
		result, err := client.Do(req)
		if err == nil {
			result.Body.Close()
		}
	}()
	return nil
}
