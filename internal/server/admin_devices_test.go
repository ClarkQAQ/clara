package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara/ent/cloud/auditentry"
	"clara/ent/cloud/session"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/secret"
	auth "clara/internal/selected/account/cloud"
	device "clara/internal/selected/devices/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/appwire"
	"connectrpc.com/connect"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func adminDeviceFixture(t *testing.T, db *store.Store) libraryFixture {
	t.Helper()
	f := newLibraryFixture(t, config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}, db, 1<<20)
	if err := db.Account.UpdateOneID("one").SetAdmin(true).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	box, err := secret.New(f.app.Auth.Config.SecretsConfigKey)
	if err != nil {
		t.Fatal(err)
	}
	f.app.Devices, err = device.New(db, box)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f libraryFixture) adminDevices(t *testing.T, accountID string) *v1.ListDevicesResponse {
	t.Helper()
	req := preferenceRequest(&v1.AdminListDevicesRequest{AccountId: accountID}, f.token["one"])
	result, err := f.app.endpoints().AdminListDevices(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	return result.Msg
}

func TestAdminCreateSSHConnectionWithoutKey(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := adminDeviceFixture(t, db)
		app, admin, member := f.app, f.token["one"], f.token["two"]
		app.Devices.SetSSHEnabled(true)
		if got := f.adminDevices(t, "two"); len(got.SshKeys) != 0 {
			t.Fatalf("opening the account created a key: %v", got)
		}
		missing := "missing"
		host := &v1.Device{Alias: "work", Address: "127.0.0.1:22", Username: "test", JumpAlias: &missing}
		put := preferenceRequest(&v1.AdminPutDeviceRequest{AccountId: "two", Device: host, CreateOnly: true}, admin)
		_, err := app.endpoints().AdminPutDevice(ctx, put)
		requireErrorDetail(t, err, "device_jump_unavailable")
		if got := f.adminDevices(t, "two"); len(got.SshKeys) != 0 || len(got.Devices) != 0 {
			t.Fatalf("failed save left configuration behind: %v", got)
		}
		host.JumpAlias = nil
		if _, err := app.endpoints().AdminPutDevice(ctx, put); err != nil {
			t.Fatal(err)
		}
		got := f.adminDevices(t, "two")
		if len(got.Devices) != 1 || len(got.SshKeys) != 1 || got.PublicKey == "" || got.Devices[0].KeyId == "" || got.Devices[0].KeyId != got.SshKeys[0].Id {
			t.Fatalf("missing default key assignment: %v", got)
		}
		own, err := app.endpoints().ListDevices(ctx, preferenceRequest(&v1.ListDevicesRequest{}, member))
		if err != nil || len(own.Msg.Devices) != 1 || own.Msg.Devices[0].Alias != host.Alias || own.Msg.PublicKey != got.PublicKey {
			t.Fatalf("owner configuration: %v %v", own, err)
		}
		if other := f.adminDevices(t, "one"); len(other.SshKeys) != 0 || len(other.Devices) != 0 {
			t.Fatalf("administrator configuration changed: %v", other)
		}

		target := &v1.Device{Alias: "target", Address: host.Address, Username: host.Username, JumpAlias: &host.Alias, KeyId: "missing"}
		put.Msg.Device = target
		_, err = app.endpoints().AdminPutDevice(ctx, put)
		requireErrorDetail(t, err, "device_key_required")
		target.KeyId = ""
		if _, err := app.endpoints().AdminPutDevice(ctx, put); err != nil {
			t.Fatal(err)
		}
		if next := f.adminDevices(t, "two"); len(next.SshKeys) != 1 || len(next.Devices) != 2 || next.Devices[0].KeyId != got.SshKeys[0].Id {
			t.Fatalf("default key not reused: %v", next)
		}
		_, err = app.endpoints().AdminDeleteDevice(ctx, preferenceRequest(&v1.AdminDeleteDeviceRequest{AccountId: "two", Alias: host.Alias}, admin))
		requireErrorDetail(t, err, "device_jump_in_use")
		_, err = app.endpoints().AdminDeleteSSHKey(ctx, preferenceRequest(&v1.AdminDeleteSSHKeyRequest{AccountId: "two", Id: got.SshKeys[0].Id}, admin))
		requireErrorDetail(t, err, "device_key_in_use")
	})
}

func TestAdminSSHConfiguration(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := adminDeviceFixture(t, db)
		app, admin, member := f.app, f.token["one"], f.token["two"]
		_, err := app.endpoints().AdminListDevices(ctx, preferenceRequest(&v1.AdminListDevicesRequest{AccountId: "one"}, member))
		requireErrorDetail(t, err, "admin_required")
		_, err = app.endpoints().AdminCreateSSHKey(ctx, preferenceRequest(&v1.AdminCreateSSHKeyRequest{AccountId: "one", Name: "invalid"}, member))
		requireErrorDetail(t, err, "admin_required")
		if _, err := app.endpoints().AdminListDevices(ctx, preferenceRequest(&v1.AdminListDevicesRequest{AccountId: "missing"}, admin)); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("missing account: %v", err)
		}
		if got := f.adminDevices(t, "two"); got.SshEnabled || len(got.SshKeys) != 0 || len(got.Devices) != 0 {
			t.Fatalf("unexpected initial SSH configuration: %v", got)
		}
		if _, err := app.endpoints().ListDevices(ctx, preferenceRequest(&v1.ListDevicesRequest{}, member)); err != nil {
			t.Fatal(err)
		}
		if count, err := db.SSHKey.Query().Count(ctx); err != nil || count != 0 {
			t.Fatalf("reading created %d keys, %v", count, err)
		}
		key, err := app.endpoints().AdminCreateSSHKey(ctx, preferenceRequest(&v1.AdminCreateSSHKeyRequest{AccountId: "two", Name: "Desktop"}, admin))
		if err != nil || key.Msg.Key.PublicKey == "" {
			t.Fatalf("create key: %v %v", key, err)
		}
		input := &v1.Device{Alias: "host", Address: "127.0.0.1:22", Username: "test", Enabled: true, KeyId: key.Msg.Key.Id}
		put := preferenceRequest(&v1.AdminPutDeviceRequest{AccountId: "two", Device: input, CreateOnly: true}, admin)
		if _, err := app.endpoints().AdminPutDevice(ctx, put); err != nil {
			t.Fatal(err)
		}
		_, err = app.endpoints().AdminPutDevice(ctx, put)
		requireErrorDetail(t, err, "device_alias_exists")
		if got := f.adminDevices(t, "two"); got.SshEnabled || len(got.SshKeys) != 1 || len(got.Devices) != 1 || got.PublicKey != key.Msg.Key.PublicKey {
			t.Fatalf("missing offline SSH configuration: %v", got)
		}
		own, err := app.endpoints().ListDevices(ctx, preferenceRequest(&v1.ListDevicesRequest{}, member))
		if err != nil || own.Msg.SshEnabled || len(own.Msg.Devices) != 0 || len(own.Msg.SshKeys) != 0 || own.Msg.PublicKey != "" {
			t.Fatalf("disabled SSH visible: %v %v", own, err)
		}
		_, err = app.endpoints().PutDevice(ctx, preferenceRequest(&v1.PutDeviceRequest{Device: input}, member))
		requireErrorDetail(t, err, "ssh_disabled")
		_, err = app.endpoints().SetDeviceEnabled(ctx, preferenceRequest(&v1.SetDeviceEnabledRequest{Alias: "host"}, member))
		requireErrorDetail(t, err, "ssh_disabled")
		_, err = app.endpoints().DeleteDevice(ctx, preferenceRequest(&v1.DeleteDeviceRequest{Alias: "host"}, member))
		requireErrorDetail(t, err, "ssh_disabled")
		_, err = app.endpoints().CreateSSHKey(ctx, preferenceRequest(&v1.CreateSSHKeyRequest{Name: "unavailable"}, member))
		requireErrorDetail(t, err, "ssh_disabled")
		_, err = app.endpoints().DeleteSSHKey(ctx, preferenceRequest(&v1.DeleteSSHKeyRequest{Id: input.KeyId}, member))
		requireErrorDetail(t, err, "ssh_disabled")
		_, err = app.endpoints().ProbeDevice(ctx, preferenceRequest(&v1.ProbeDeviceRequest{Alias: "host"}, member))
		requireErrorDetail(t, err, "ssh_disabled")
		probe := preferenceRequest(&v1.AdminProbeDeviceRequest{AccountId: "two", Alias: "host"}, admin)
		_, err = app.endpoints().AdminProbeDevice(ctx, probe)
		requireErrorDetail(t, err, "ssh_disabled")
		app.Devices.SetSSHEnabled(true)
		own, err = app.endpoints().ListDevices(ctx, preferenceRequest(&v1.ListDevicesRequest{}, member))
		if err != nil || !own.Msg.SshEnabled || len(own.Msg.Devices) != 1 || own.Msg.PublicKey != key.Msg.Key.PublicKey {
			t.Fatalf("restored SSH configuration: %v %v", own, err)
		}
		if got, err := app.endpoints().ListDevices(ctx, preferenceRequest(&v1.ListDevicesRequest{}, admin)); err != nil || len(got.Msg.Devices) != 0 || len(got.Msg.SshKeys) != 1 || got.Msg.PublicKey == key.Msg.Key.PublicKey {
			t.Fatalf("default key or owner isolation failed: %v %v", got, err)
		}
		// A legacy entry without a key fails the probe deterministically without dialing.
		if err := db.Device.Create().SetAccountID("two").SetAlias("legacy").SetAddress(input.Address).SetUsername("user").SetFingerprint("").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		probe.Msg.Alias = "legacy"
		if result, err := app.endpoints().AdminProbeDevice(ctx, probe); err != nil || result.Msg.Failure != "configuration" || result.Msg.Connected {
			t.Fatalf("probe result: %v %v", result, err)
		}
		if err := db.Account.UpdateOneID("two").SetDisabled(true).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		_, err = app.endpoints().AdminProbeDevice(ctx, probe)
		requireErrorDetail(t, err, "account_inactive")
		app.Devices.SetSSHEnabled(false)
		if _, err := app.endpoints().AdminSetDeviceEnabled(ctx, preferenceRequest(&v1.AdminSetDeviceEnabledRequest{AccountId: "two", Alias: "host"}, admin)); err != nil {
			t.Fatal(err)
		}
		if got := f.adminDevices(t, "two"); len(got.Devices) != 2 || got.Devices[0].Enabled {
			t.Fatalf("offline configuration not updated: %v", got)
		}
		if _, err := app.endpoints().AdminDeleteDevice(ctx, preferenceRequest(&v1.AdminDeleteDeviceRequest{AccountId: "two", Alias: "host"}, admin)); err != nil {
			t.Fatal(err)
		}
		if _, err := app.endpoints().AdminDeleteSSHKey(ctx, preferenceRequest(&v1.AdminDeleteSSHKeyRequest{AccountId: "two", Id: input.KeyId}, admin)); err != nil {
			t.Fatal(err)
		}
		if got := f.adminDevices(t, "two"); len(got.SshKeys) != 0 || len(got.Devices) != 1 || got.Devices[0].Alias != "legacy" {
			t.Fatalf("configuration with no keys: %v", got)
		}
		for _, action := range []string{"account.ssh_key.create", "account.ssh.put", "account.ssh.probe", "account.ssh.status", "account.ssh.delete", "account.ssh_key.delete"} {
			row, err := db.AuditEntry.Query().Where(auditentry.ActionEQ(action)).Only(ctx)
			if err != nil || row.ActorID != "one" || row.IdentityID != "one" || row.TargetID != "two" || len(row.DetailsJSON) == 0 ||
				strings.Contains(string(row.DetailsJSON), key.Msg.Key.PublicKey) {
				t.Fatalf("audit %s: %v %v", action, row, err)
			}
		}
	})
}

func TestAdminDesktopRevocation(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		f := adminDeviceFixture(t, db)
		app, admin, member := f.app, f.token["one"], f.token["two"]
		site := httptest.NewServer(app.Handler(app.Auth.Config))
		defer site.Close()
		const redirect = "http://127.0.0.1:49701/oauth/callback"
		const clientID = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
		code, err := app.Auth.AuthorizeDesktop(ctx, "Bearer "+member, redirect, "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM")
		if err != nil {
			t.Fatal(err)
		}
		token, err := app.Auth.ExchangeDesktopCode(ctx, redirect, code, "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk",
			auth.SessionClient{ID: clientID, DeviceName: "Laptop", Platform: "linux"})
		if err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
		if err := db.Session.Create().SetAccountID("two").SetID("another").SetDesktop(true).SetClientID("other").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := db.TrustedDevice.Create().SetID("trust").SetAccountID("two").SetClientID(clientID).SetDesktop(true).SetPlatform("linux").SetDeviceName("Laptop").SetBrowser("").SetTrustedAt(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		//nolint:bodyclose // websocket.Dial owns the handshake body, including on failure.
		conn, _, err := websocket.Dial(ctx, site.URL+"/api/desktop/connect?version=2", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		if err := wsjson.Write(ctx, conn, appwire.DesktopHello{Home: "/home/test", Shell: "sh"}); err != nil {
			t.Fatal(err)
		}
		state := func(on bool) {
			t.Helper()
			var req appwire.DesktopRequest
			if err := wsjson.Read(ctx, conn, &req); err != nil || req.Method != "state" || req.Enabled != on {
				t.Fatalf("expected enabled %v: %+v %v", on, req, err)
			}
		}
		state(true)
		toggle := &v1.AdminSetDesktopDeviceEnabledRequest{AccountId: "two", Id: clientID}
		_, err = app.endpoints().AdminSetDesktopDeviceEnabled(ctx, preferenceRequest(toggle, member))
		requireErrorDetail(t, err, "admin_required")
		if _, err := app.endpoints().AdminSetDesktopDeviceEnabled(ctx, preferenceRequest(toggle, admin)); err != nil {
			t.Fatal(err)
		}
		state(false)
		rename := func(actor, account, name string) error {
			_, err := app.endpoints().AdminRenameDesktopDevice(ctx, preferenceRequest(&v1.AdminRenameDesktopDeviceRequest{AccountId: account, Id: clientID, Name: name}, actor))
			return err
		}
		requireErrorDetail(t, rename(member, "two", "invalid"), "admin_required")
		requireErrorDetail(t, rename(admin, "two", "   "), "desktop_name_invalid")
		if err := rename(admin, "one", "invalid"); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("wrong account rename: %v", err)
		}
		if err := rename(admin, "two", "  Office Laptop  "); err != nil {
			t.Fatal(err)
		}
		list, err := app.endpoints().AdminListDevices(ctx, preferenceRequest(&v1.AdminListDevicesRequest{AccountId: "two"}, admin))
		if err != nil || len(list.Msg.DesktopDevices) != 1 {
			t.Fatalf("admin desktop list: %v %v", list, err)
		}
		d := list.Msg.DesktopDevices[0]
		if !d.Online || d.Enabled || d.SessionId != id || d.Name != "Office Laptop" {
			t.Fatalf("wrong desktop: %v", d)
		}
		own, err := app.endpoints().ListDevices(ctx, preferenceRequest(&v1.ListDevicesRequest{}, member))
		if err != nil || len(own.Msg.DesktopDevices) != 1 || own.Msg.DesktopDevices[0].Name != d.Name {
			t.Fatalf("desktop name for owner: %v %v", own, err)
		}
		audit, err := db.AuditEntry.Query().Where(auditentry.ActionEQ("account.desktop.rename")).Only(ctx)
		if err != nil || audit.ActorID != "one" || audit.IdentityID != "one" || audit.TargetID != "two" {
			t.Fatalf("desktop rename audit: %v %v", audit, err)
		}
		var details map[string]string
		if err := json.Unmarshal(audit.DetailsJSON, &details); err != nil || details["device_id"] != clientID || details["name"] != d.Name {
			t.Fatalf("desktop rename details: %v %v", details, err)
		}
		toggle.Enabled = true
		if _, err := app.endpoints().AdminSetDesktopDeviceEnabled(ctx, preferenceRequest(toggle, admin)); err != nil {
			t.Fatal(err)
		}
		state(true)
		revoke := func(actor, account, sessionID string) error {
			_, err := app.endpoints().AdminRevokeDesktopDevice(ctx, preferenceRequest(&v1.AdminRevokeDesktopDeviceRequest{AccountId: account, SessionId: sessionID}, actor))
			return err
		}
		requireErrorDetail(t, revoke(member, "two", id), "admin_required")
		browserID := fmt.Sprintf("%x", sha256.Sum256([]byte(member)))
		if err := revoke(admin, "one", id); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("wrong account revocation: %v", err)
		}
		if err := revoke(admin, "two", browserID); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("browser revocation: %v", err)
		}
		closed := make(chan error, 1)
		go func() {
			_, _, err := conn.Read(ctx)
			closed <- err
		}()
		if err := revoke(admin, "two", id); err != nil {
			t.Fatal(err)
		}
		if err := <-closed; websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
			t.Fatalf("desktop still connected: %v", err)
		}
		if remaining, err := db.Session.Query().Where(session.AccountIDEQ("two"), session.IDIn(browserID, "another")).Count(ctx); err != nil || remaining != 2 {
			t.Fatalf("unrelated sessions affected: %d %v", remaining, err)
		}
		if count, err := db.TrustedDevice.Query().Count(ctx); err != nil || count != 0 {
			t.Fatalf("desktop trust not removed: %d %v", count, err)
		}
		row, err := db.AuditEntry.Query().Where(auditentry.ActionEQ("account.session.revoke")).Only(ctx)
		if err != nil || row.ActorID != "one" || row.IdentityID != "one" || row.TargetID != "two" || row.ClientType != "desktop" || row.DeviceName != "Laptop" {
			t.Fatalf("wrong revocation audit: %v %v", row, err)
		}
		if n, err := db.AuditEntry.Query().Where(auditentry.ActionEQ("account.desktop.status"), auditentry.TargetIDEQ("two"), auditentry.ActorIDEQ("one")).Count(ctx); err != nil || n != 2 {
			t.Fatalf("pause/resume audit: %d %v", n, err)
		}
	})
}
