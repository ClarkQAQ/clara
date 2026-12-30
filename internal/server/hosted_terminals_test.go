package server

import (
	"encoding/json"
	"net/url"
	"os"
	"testing"

	"clara/internal/agent"
	v1 "clara/internal/rpc/cloud/v1"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/desktopfixture"
	"clara/pkg/tool/terminal"
	"connectrpc.com/connect"
)

// The fixture runs the desktop connector inside the test binary, including its PTY subprocess.
func TestMain(m *testing.M) {
	if terminal.RunHost() {
		return
	}
	os.Exit(m.Run())
}

func TestHostedTerminalSettings(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := adminDeviceFixture(t, db)
		app, admin, owner := f.app, f.token["one"], f.token["two"]
		app.Agents = agent.New(db, app.Blobs, app.Devices, nil, 1, app.Log)
		chat, err := app.Agents.Conversations.Create(ctx, "two", "staging project", false)
		if err != nil {
			t.Fatal(err)
		}
		action := func(input string) error {
			_, err := app.TerminalAction(ctx, preferenceRequest(&v1.TerminalActionRequest{Id: chat.ID, Actor: "web", ActionJson: input}, owner))
			return err
		}
		if err := action(`{"op":"open","wait":"none"}`); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("local terminal: %v", err)
		}
		const deviceID = "ABCD-1234_abcd"
		_, path := desktopfixture.Home(t)
		desktopfixture.Connect(t, app.Devices, "two", deviceID)
		cwd := (&url.URL{Scheme: "device", Host: deviceID, Path: path}).String()
		openWindow := func(name string) error {
			raw, err := json.Marshal(map[string]string{"op": "open", "wait": "none", "cwd": cwd, "name": name})
			if err != nil {
				return err
			}
			return action(string(raw))
		}
		open := func() string {
			t.Helper()
			if err := openWindow(""); err != nil {
				t.Fatal(err)
			}
			if err := action(`{"op":"rename","window":1,"name":"build"}`); err != nil {
				t.Fatal(err)
			}
			response, err := app.ListDevices(ctx, preferenceRequest(&v1.ListDevicesRequest{}, owner))
			if err != nil || len(response.Msg.Terminals) != 1 {
				t.Fatalf("list: %v %v", response, err)
			}
			w := response.Msg.Terminals[0]
			if w.Name != "build" || w.Scheme != "device" || w.Alias != deviceID || w.ConversationTitle != chat.Title || w.Status != "running" {
				t.Fatalf("window %v", w)
			}
			return w.Id
		}
		id := open()
		if err := openWindow("build"); connect.CodeOf(err) != connect.CodeAlreadyExists {
			t.Fatalf("duplicate name: %v", err)
		}
		if err := action(`{"op":"rename","window":2,"name":"missing"}`); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("missing terminal: %v", err)
		}
		if got := f.adminDevices(t, "two").Terminals; len(got) != 1 || got[0].ConversationTitle != "" || got[0].Name != "" || got[0].Id != id {
			t.Fatalf("admin metadata: %v", got)
		}
		if _, err := app.CloseHostedTerminal(ctx, preferenceRequest(&v1.CloseHostedTerminalRequest{Id: id}, admin)); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("cross-account close: %v", err)
		}
		if _, err := app.AdminCloseHostedTerminal(ctx, preferenceRequest(&v1.AdminCloseHostedTerminalRequest{Id: id, AccountId: "two"}, owner)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("admin required: %v", err)
		}
		if _, err := app.Agents.Conversations.SetLocked(ctx, "two", chat.ID, true); err != nil {
			t.Fatal(err)
		}
		if _, err := app.CloseHostedTerminal(ctx, preferenceRequest(&v1.CloseHostedTerminalRequest{Id: id}, owner)); err == nil {
			t.Fatal("closed a locked chat")
		}
		if _, err := app.Agents.Conversations.SetLocked(ctx, "two", chat.ID, false); err != nil {
			t.Fatal(err)
		}
		if _, err := app.CloseHostedTerminal(ctx, preferenceRequest(&v1.CloseHostedTerminalRequest{Id: id}, owner)); err != nil {
			t.Fatal(err)
		}
		id = open()
		if _, err := app.AdminCloseHostedTerminal(ctx, preferenceRequest(&v1.AdminCloseHostedTerminalRequest{Id: id, AccountId: "two"}, admin)); err != nil {
			t.Fatal(err)
		}
		if got := f.adminDevices(t, "two").Terminals; len(got) > 0 {
			t.Fatalf("closed windows still listed: %v", got)
		}
	})
}
