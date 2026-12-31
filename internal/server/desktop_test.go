package server

import (
	"bytes"
	"context"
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
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/secret"
	device "clara/internal/selected/devices/cloud"
	deviceagent "clara/internal/selected/devices/code"
	relay "clara/internal/selected/models/cloud"
	setting "clara/internal/selected/settings/code"
	store "clara/internal/store/cloud"
	"clara/pkg/appwire"
	"clara/pkg/model"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/tool/shell"
	"clara/pkg/util/errs"
	"connectrpc.com/connect"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestDesktopDeviceRename(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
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
			_, err := f.app.endpoints().RenameDesktopDevice(ctx, preferenceRequest(&v1.RenameDesktopDeviceRequest{Id: id, Name: name}, f.token["two"]))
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
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 8 << 20}
		fixture := newLibraryFixture(t, cfg, db, 10<<20)
		app := fixture.app
		box, err := secret.New(app.Auth.Config.SecretsConfigKey)
		if err != nil {
			t.Fatal(err)
		}
		app.Devices, err = device.New(db, box)
		if err != nil {
			t.Fatal(err)
		}
		app.Relay, err = relay.New(db, app.Auth, app.Auth.Config, app.Log)
		if err != nil {
			t.Fatal(err)
		}
		defer app.Relay.Close()
		app.Relay.ModelDemo = true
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
		login := func() deviceagent.Session {
			t.Helper()
			path := os.Getenv("PATH")
			t.Setenv("PATH", "")
			defer t.Setenv("PATH", path)
			login, err := deviceagent.Login(ctx, home, deviceagent.LoginOptions{Instance: site.URL, Method: deviceagent.Browser, Show: func(link deviceagent.LoginLink) {
				if err := authorizeTestDesktop(ctx, app, browser, link.URL); err != nil {
					t.Fatal(err)
				}
			}})
			if err != nil {
				t.Fatal(err)
			}
			return login
		}
		status := make(chan deviceagent.State, 16)
		expect := func(state deviceagent.State) {
			t.Helper()
			select {
			case s := <-status:
				if s != state {
					t.Fatalf("device status %s, want %s", s, state)
				}
			case <-ctx.Done():
				t.Fatalf("waiting for device status %s", state)
			}
		}
		start := func() func(bool) {
			t.Helper()
			runCtx, stop := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() {
				done <- deviceagent.Run(runCtx, home, nil, func(s deviceagent.State) { status <- s })
			}()
			var once sync.Once
			return func(revoked bool) {
				once.Do(func() {
					if !revoked {
						stop()
					}
					defer stop()
					err := <-done
					if revoked && !errors.Is(err, deviceagent.ErrRevoked) || !revoked && err != nil {
						t.Errorf("device stopped (revoked=%v): %v", revoked, err)
					}
					expect(deviceagent.Disconnected)
				})
			}
		}
		list := func(actor string) []*v1.DesktopDevice {
			t.Helper()
			items, err := app.endpoints().ListDevices(ctx, preferenceRequest(&v1.ListDevicesRequest{}, fixture.token[actor]))
			if err != nil {
				t.Fatal(err)
			}
			return items.Msg.DesktopDevices
		}
		session := login()
		checkModels := func() {
			t.Helper()
			current, err := deviceagent.ReadSession(home)
			if err != nil || current != session {
				t.Fatalf("device operation changed the shared login: %v", err)
			}
			code, err := (setting.Config{Home: home}).RefreshCloud(ctx)
			if err != nil || code.CloudError != nil || code.DefaultModel != "demo" || len(code.Models) != 1 {
				t.Fatalf("model catalog unavailable: %v, %v", err, code.CloudError)
			}
			factory, err := code.Factory()
			if err != nil {
				t.Fatal(err)
			}
			client, err := factory(ctx, code.DefaultModel)
			if err != nil {
				t.Fatal(err)
			}
			reply, err := client.Generate(ctx, model.Call{Prompt: []model.Message{model.NewUserMessage("hello")}})
			if err != nil || reply == nil || !strings.Contains(reply.Content.Text(), "Demo reply") {
				t.Fatalf("model response unavailable: %v", err)
			}
		}
		checkModels()
		if len(list("one")) != 0 {
			t.Fatal("sign-in alone registered a device")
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
		checkOlderConnector(t, ctx, app.Devices, session, await)
		await(false)
		checkModels()
		stop := start()
		defer func() { stop(false) }()
		expect(deviceagent.Connecting)
		expect(deviceagent.Connected)
		d := await(true)
		if d.Id != session.Device || d.Name == "" || d.SessionId == "" || d.LastSeenAt == 0 || !d.Enabled || len(list("two")) != 0 {
			t.Fatalf("unexpected desktop %v", d)
		}
		change := func(actor string, on bool) error {
			_, err := app.endpoints().SetDesktopDeviceEnabled(ctx, preferenceRequest(&v1.SetDesktopDeviceEnabledRequest{Id: d.Id, Enabled: on}, fixture.token[actor]))
			return err
		}
		if err := change("two", false); err == nil {
			t.Fatal("another account changed the connection")
		}
		rename := func(actor, name string) error {
			_, err := app.endpoints().RenameDesktopDevice(ctx, preferenceRequest(&v1.RenameDesktopDeviceRequest{Id: d.Id, Name: name}, fixture.token[actor]))
			return err
		}
		if err := rename("two", "foreign"); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("another account's connection: %v", err)
		}
		if _, _, err := app.Devices.DesktopFiles(ctx, "two", d.Id); err == nil {
			t.Fatal("another account accessed files")
		}
		root := filepath.ToSlash(t.TempDir())
		if runtime.GOOS == "windows" {
			// Directory listings must keep the drive spelling used by the caller.
			root = "/" + strings.ToLower(root[:1]) + root[1:]
		}
		files, closeFiles, err := app.Devices.DesktopFiles(ctx, "one", d.Id)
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
		refs, err := app.endpoints().SearchDevices(ctx, preferenceRequest(&v1.SearchDevicesRequest{Query: "开发机"}, browser))
		if err != nil || len(refs.Msg.Devices) != 1 || refs.Msg.Devices[0].Id != d.Id || refs.Msg.Devices[0].Name != "开发机 Mac" {
			t.Fatalf("renamed desktop reference: %v %v", refs, err)
		}
		checkDesktopFiles(t, ctx, files, corefs.Path(root))
		run := func(ctx context.Context, cmd string) (shell.CommandResult, error) {
			return app.Devices.DesktopCommand(ctx, "one", d.Id, shell.Spec{Command: cmd, Workdir: root, Timeout: time.Minute, MaxOutput: 64 << 10})
		}
		if result, err := run(ctx, "echo device-test"); err != nil || result.ExitCode != 0 || !strings.Contains(result.Output, "device-test") {
			t.Fatalf("device command %+v %v", result, err)
		}
		if runtime.GOOS != "windows" {
			body := bytes.Repeat([]byte("中文"), appwire.DesktopChunkSize/6+1)
			if err := os.WriteFile(filepath.Join(root, "output"), body, 0600); err != nil {
				t.Fatal(err)
			}
			result, err := run(ctx, "echo ran >> executions && cat output")
			if err != nil || result.ExitCode != 0 || !bytes.Equal([]byte(result.Output), body) {
				t.Fatalf("received %d of %d output bytes, exit %d: %v", len(result.Output), len(body), result.ExitCode, err)
			}
			if count, err := os.ReadFile(filepath.Join(root, "executions")); err != nil || string(count) != "ran\n" {
				t.Fatalf("command execution log: %q, %v", count, err)
			}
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
		checkModels()
		if _, err := files.Stat(ctx, corefs.Path(root)); err == nil {
			t.Fatal("paused file operations still available")
		}
		stop(false)
		checkModels()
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
		checkModels()
		if _, err := run(ctx, "echo resumed"); err != nil {
			t.Fatal(err)
		}
		if _, err := app.endpoints().RevokeSession(ctx, preferenceRequest(&v1.RevokeSessionRequest{Id: d.SessionId}, browser)); err != nil {
			t.Fatal(err)
		}
		stop(true)
		desktopModelRequest(t, site.Config.Handler, session.Token, "models", "", http.StatusUnauthorized, "login_required")
		desktopModelRequest(t, site.Config.Handler, session.Token, "responses", `{"model":"demo","input":"hello"}`, http.StatusUnauthorized, "login_required")
		if len(list("one")) != 0 {
			t.Fatal("revoked connection still listed")
		}
		if err := rename("one", "Revoked"); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("renaming a revoked connection: %v", err)
		}
		if _, err := run(ctx, "echo revoked"); err == nil {
			t.Fatal("revoked connection still available")
		}
		if state, err := deviceagent.ReadSession(home); err != nil || state.Token != "" {
			t.Fatalf("revoked credential still present: %v", err)
		}
		login()
		stop = start()
		expect(deviceagent.Connecting)
		expect(deviceagent.Connected)
		if got := await(true); got.Id != d.Id || got.SessionId == d.SessionId || got.Name != "Home" {
			t.Fatalf("reauthorized desktop: %v", got)
		}
	})
}

func checkOlderConnector(t *testing.T, ctx context.Context, devices *device.Service, session deviceagent.Session, await func(bool) *v1.DesktopDevice) {
	t.Helper()
	//nolint:bodyclose // websocket.Dial owns the handshake body, including on failure.
	conn, _, err := websocket.Dial(ctx, session.Instance+"/api/desktop/connect?version=2", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + session.Token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err := wsjson.Write(ctx, conn, appwire.DesktopHello{Home: "/home", Shell: "sh"}); err != nil {
		t.Fatal(err)
	}
	var state appwire.DesktopRequest
	if err := wsjson.Read(ctx, conn, &state); err != nil || state.Method != "state" || !state.Enabled {
		t.Fatalf("older connector state: %+v, %v", state, err)
	}
	d := await(true)
	files, closeFiles, err := devices.DesktopFiles(ctx, "one", d.Id)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFiles()
	done := make(chan error, 1)
	go func() {
		_, err := devices.DesktopCommand(ctx, "one", d.Id, shell.Spec{Command: "echo ran"})
		if !errs.IsCode(err, errs.CodeUnsupported) || !strings.Contains(err.Error(), "Clara Code") {
			t.Errorf("older connector command: %v", err)
		}
		_, err = files.Stat(ctx, "/home")
		done <- err
	}()
	// The failed command must not consume a request ID or reach the wire.
	var request appwire.DesktopRequest
	if err := wsjson.Read(ctx, conn, &request); err != nil || request.Method != "stat" || request.ID != 1 || request.OutputChunks {
		t.Fatalf("first file request: %+v, %v", request, err)
	}
	if err := wsjson.Write(ctx, conn, appwire.DesktopResponse{ID: request.ID, Entry: &corefs.Entry{Path: request.Path}}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("older connector file access: %v", err)
	}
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
	for _, limit := range []int64{0, 64<<20 + 1} {
		if got, err := files.ReadFile(ctx, name, limit); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("read file with limit %d: %d bytes, %v", limit, len(got), err)
		}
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

func authorizeTestDesktop(ctx context.Context, app *Server, browser, address string) error {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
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
