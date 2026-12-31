package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"testing"

	ent "clara/ent/cloud"
	v1 "clara/internal/rpc/cloud/v1"
	agent "clara/internal/selected/agent/cloud"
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
		app.Agents = agent.New(db, app.Blobs, app.Devices, nil, 1, app.Log).Services
		chat, err := app.Agents.Conversations.Create(ctx, "two", "staging project", false)
		if err != nil {
			t.Fatal(err)
		}
		action := func(input string) error {
			_, err := app.endpoints().TerminalAction(ctx, preferenceRequest(&v1.TerminalActionRequest{Id: chat.ID, Actor: "web", ActionJson: input}, owner))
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
			response, err := app.endpoints().ListDevices(ctx, preferenceRequest(&v1.ListDevicesRequest{}, owner))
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
		if _, err := app.endpoints().CloseHostedTerminal(ctx, preferenceRequest(&v1.CloseHostedTerminalRequest{Id: id}, admin)); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("cross-account close: %v", err)
		}
		if _, err := app.endpoints().AdminCloseHostedTerminal(ctx, preferenceRequest(&v1.AdminCloseHostedTerminalRequest{Id: id, AccountId: "two"}, owner)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("admin required: %v", err)
		}
		if _, err := app.Agents.Conversations.SetLocked(ctx, "two", chat.ID, true); err != nil {
			t.Fatal(err)
		}
		if _, err := app.endpoints().CloseHostedTerminal(ctx, preferenceRequest(&v1.CloseHostedTerminalRequest{Id: id}, owner)); err == nil {
			t.Fatal("closed a locked chat")
		}
		if _, err := app.Agents.Conversations.SetLocked(ctx, "two", chat.ID, false); err != nil {
			t.Fatal(err)
		}
		if _, err := app.endpoints().CloseHostedTerminal(ctx, preferenceRequest(&v1.CloseHostedTerminalRequest{Id: id}, owner)); err != nil {
			t.Fatal(err)
		}
		id = open()
		if _, err := app.endpoints().AdminCloseHostedTerminal(ctx, preferenceRequest(&v1.AdminCloseHostedTerminalRequest{Id: id, AccountId: "two"}, admin)); err != nil {
			t.Fatal(err)
		}
		if got := f.adminDevices(t, "two").Terminals; len(got) > 0 {
			t.Fatalf("closed windows still listed: %v", got)
		}
	})
}

func TestHostedTerminalOfflineRPC(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := adminDeviceFixture(t, db)
		app, admin, owner := f.app, f.token["one"], f.token["two"]
		app.Agents = agent.New(db, app.Blobs, app.Devices, nil, 1, app.Log).Services
		chat, err := app.Agents.Conversations.Create(ctx, "two", "private chat", false)
		if err != nil {
			t.Fatal(err)
		}
		const state = `{"Windows":{"offline":{"terminal":"offline","window":1,"name":"build","cwd":"device://host/home","running":true,"status":"running","cols":80,"rows":24}}}`
		db.TerminalSession.Create().SetID(chat.ID).SetConversationID(chat.ID).SetState([]byte(state)).ExecX(ctx)
		db.HostedTerminal.Create().SetID("offline").SetAccountID("two").SetConversationID(chat.ID).
			SetScheme("device").SetAlias("host").SetNumber(1).SetName("build").SetStatus("running").ExecX(ctx)
		remove := &v1.RemovePendingTerminalCloseRequest{Id: "offline"}
		removeAdmin := &v1.AdminRemovePendingTerminalCloseRequest{Id: "offline", AccountId: "two"}
		if _, err := app.endpoints().RemovePendingTerminalClose(ctx, preferenceRequest(remove, owner)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("removed an attached terminal: %v", err)
		}
		if _, err := app.endpoints().AdminRemovePendingTerminalClose(ctx, preferenceRequest(removeAdmin, owner)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("admin required: %v", err)
		}
		action := func(input string) string {
			t.Helper()
			r, err := app.endpoints().TerminalAction(ctx, preferenceRequest(&v1.TerminalActionRequest{Id: chat.ID, Actor: "web", ActionJson: input}, owner))
			if err != nil {
				t.Fatal(err)
			}
			return r.Msg.ResultJson
		}
		check := action(`{"op":"close","window":1,"ifIdle":true,"requestId":"check"}`)
		var reply struct {
			Busy, PendingClose bool
			Terminal           string
		}
		if json.Unmarshal([]byte(check), &reply) != nil || !reply.Busy || reply.PendingClose || db.HostedTerminal.GetX(ctx, "offline").ConversationID != chat.ID {
			t.Fatalf("missing confirmation: %s", check)
		}
		// Fail the checkpoint after unlinking the hosted window in the same transaction.
		inject := true
		db.TerminalSession.Use(func(next ent.Mutator) ent.Mutator {
			return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
				state, _ := mutation.(*ent.TerminalSessionMutation).State()
				if inject && bytes.Contains(state, []byte(`"pendingClose":true`)) {
					inject = false
					return nil, errors.New("injected terminal checkpoint failure")
				}
				return next.Mutate(ctx, mutation)
			})
		})
		failed := &v1.TerminalActionRequest{Id: chat.ID, Actor: "web", ActionJson: `{"op":"close","window":1,"requestId":"rollback"}`}
		if _, err := app.endpoints().TerminalAction(ctx, preferenceRequest(failed, owner)); inject || connect.CodeOf(err) != connect.CodeInternal {
			t.Fatalf("checkpoint failure: %v", err)
		}
		if w := db.HostedTerminal.GetX(ctx, "offline"); w.ConversationID != chat.ID || w.Status == "closing" || w.Name != "build" {
			t.Fatalf("partial close survived rollback: %v", w)
		}
		const confirm = `{"op":"close","window":1,"requestId":"confirm"}`
		result := action(confirm)
		if json.Unmarshal([]byte(result), &reply) != nil || !reply.PendingClose || reply.Terminal != "offline" {
			t.Fatalf("missing pending result: %s", result)
		}
		app.Agents.Terminals.Shutdown()
		if replay := action(confirm); replay != result {
			t.Fatalf("lost close receipt: %s", replay)
		}
		w := db.HostedTerminal.GetX(ctx, "offline")
		if w.Name != "" || w.ConversationID != "" || w.Status != "closing" {
			t.Fatalf("pending close: %+v", w)
		}
		retry, err := app.endpoints().CloseHostedTerminal(ctx, preferenceRequest(&v1.CloseHostedTerminalRequest{Id: w.ID}, owner))
		if err != nil || !retry.Msg.PendingClose {
			t.Fatalf("owner retry: %v %v", retry, err)
		}
		retry, err = app.endpoints().AdminCloseHostedTerminal(ctx, preferenceRequest(&v1.AdminCloseHostedTerminalRequest{Id: w.ID, AccountId: "two"}, admin))
		if err != nil || !retry.Msg.PendingClose {
			t.Fatalf("admin retry: %v %v", retry, err)
		}
		if _, err := app.endpoints().RemovePendingTerminalClose(ctx, preferenceRequest(remove, admin)); err != nil {
			t.Fatal(err)
		}
		if got := f.adminDevices(t, "two").Terminals; len(got) != 1 || got[0].Id != w.ID || got[0].Status != "closing" {
			t.Fatalf("cross-account removal: %v", got)
		}
		if _, err := app.endpoints().AdminRemovePendingTerminalClose(ctx, preferenceRequest(removeAdmin, admin)); err != nil {
			t.Fatal(err)
		}
		if db.HostedTerminal.Query().ExistX(ctx) {
			t.Fatal("pending close not removed")
		}
		if _, err := app.endpoints().RemovePendingTerminalClose(ctx, preferenceRequest(remove, owner)); err != nil {
			t.Fatalf("repeated removal: %v", err)
		}
	})
}
