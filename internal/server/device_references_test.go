package server

import (
	"testing"

	"clara/ent/cloud/message"
	v1 "clara/internal/rpc/cloud/v1"
	agent "clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/chat/cloud/api"
	device "clara/internal/selected/devices/cloud"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func TestDeviceReferenceLifecycle(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		f := adminDeviceFixture(t, db)
		app := f.app
		app.Agents = agent.New(db, app.Blobs, app.Devices, demo.Fixture{}, 1, app.Log).Services
		app.Devices.SetSSHEnabled(true)
		search := func(query, cursor string, limit int32) *v1.SearchDevicesResponse {
			t.Helper()
			page, err := app.endpoints().SearchDevices(ctx, wikiRequest(f, "two", &v1.SearchDevicesRequest{Query: query, Cursor: cursor, Limit: limit}))
			if err != nil {
				t.Fatal(err)
			}
			return page.Msg
		}
		if page := search("", "", 3); len(page.Devices) != 0 || page.NextCursor != "" {
			t.Fatalf("initial devices: %v", page)
		}
		if count, err := db.SSHKey.Query().Count(ctx); err != nil || count != 0 {
			t.Fatalf("search created %d keys: %v", count, err)
		}
		for _, config := range []device.Config{
			{AccountID: "two", Alias: "edge", Enabled: true},
			{AccountID: "two", Alias: "host-z", Enabled: true, JumpAlias: "edge"},
			{AccountID: "two", Alias: "host-a", Enabled: true},
			{AccountID: "two", Alias: "host-off"},
			{AccountID: "one", Alias: "host-foreign", Enabled: true},
		} {
			config.Address, config.Username = "127.0.0.1:22", "fixture"
			if err := app.Devices.Put(ctx, config); err != nil {
				t.Fatal(err)
			}
		}
		first := search(" HOST ", "", 1)
		if len(first.Devices) != 1 || first.Devices[0].Id != "host-a" || first.NextCursor == "" {
			t.Fatalf("first page: %v", first)
		}
		for _, invalid := range []*v1.SearchDevicesRequest{{Query: "other", Cursor: first.NextCursor}, {Cursor: "bad"}, {Limit: -1}} {
			if _, err := app.endpoints().SearchDevices(ctx, wikiRequest(f, "two", invalid)); connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("invalid search %v: %v", invalid, err)
			}
		}
		second := search("host", first.NextCursor, 20)
		host := &v1.ComposerDevice{Kind: "ssh", Id: "host-z", Name: "host-z"}
		if len(second.Devices) != 1 || !proto.Equal(second.Devices[0], host) || second.NextCursor != "" {
			t.Fatalf("second page: %v", second)
		}
		chat, err := app.Agents.Conversations.Create(ctx, "two", "Current", false)
		if err != nil {
			t.Fatal(err)
		}
		mention := func(value *v1.ComposerDevice) *v1.ComposerPart {
			return &v1.ComposerPart{Value: &v1.ComposerPart_Device{Device: value}}
		}
		for _, bad := range []*v1.ComposerDevice{
			{Kind: "ssh", Id: "host-foreign", Name: "host-foreign"},
			{Kind: "ssh", Id: "host-off", Name: "host-off"},
			{Kind: "ssh", Id: "host-z", Name: "host-a"},
			{Kind: "desktop", Id: "host-z", Name: "host-z"},
			{Kind: "invalid", Id: "host-z", Name: "host-z"},
		} {
			_, err := app.endpoints().SendMessage(ctx, wikiRequest(f, "two", &v1.SendMessageRequest{
				Id: chat.ID, ComposerContent: &v1.ComposerContent{Parts: []*v1.ComposerPart{mention(host), mention(bad)}},
			}))
			if detail := requireErrorDetail(t, err, "device_reference_unavailable"); detail.Params["name"] != bad.Name {
				t.Fatalf("unavailable device: %v", detail)
			}
		}
		content := &v1.ComposerContent{Parts: []*v1.ComposerPart{mention(host), {Value: &v1.ComposerPart_Text{Text: " + "}}, mention(host)}}
		input := &v1.SendMessageRequest{Id: chat.ID, RequestId: "devices", ComposerContent: content}
		sent, err := app.endpoints().SendMessage(ctx, wikiRequest(f, "two", input))
		if err != nil {
			t.Fatal(err)
		}
		key := sent.Msg.MessageId
		row, err := db.Message.Query().Where(message.KeyEQ(key)).Only(ctx)
		if err != nil || row.Body != "host-z + host-z" || !proto.Equal(chatapi.AsComposerContent(row.ComposerContent), content) {
			t.Fatalf("stored message: %v, %v", row, err)
		}
		if err := app.Devices.SetEnabled(ctx, "two", "edge", false); err != nil {
			t.Fatal(err)
		}
		if page := search("", "", 0); len(page.Devices) != 1 || page.Devices[0].Id != "host-a" {
			t.Fatalf("disabled jump host: %v", page)
		}
		if retry, err := app.endpoints().SendMessage(ctx, wikiRequest(f, "two", input)); err != nil || retry.Msg.MessageId != key {
			t.Fatalf("retry of accepted input: %v, %v", retry, err)
		}
		snapshot, err := app.endpoints().GetTimeline(ctx, wikiRequest(f, "two", &v1.GetTimelineRequest{Id: chat.ID}))
		if err != nil || len(snapshot.Msg.Messages) != 1 || snapshot.Msg.Messages[0].Text != row.Body ||
			!proto.Equal(snapshot.Msg.Messages[0].ComposerContent, content) || !proto.Equal(snapshot.Msg.GetEditableInput().GetComposerContent(), content) {
			t.Fatalf("timeline after disabling device: %v, %v", snapshot, err)
		}
		edit := &v1.RegenerateReplyRequest{
			Id: chat.ID, Target: &v1.RegenerateReplyRequest_TurnId{TurnId: sent.Msg.TurnId},
			Edit: &v1.TurnInputEdit{MessageId: key, RequestId: "edit-device", ComposerContent: content},
		}
		_, err = app.endpoints().RegenerateReply(ctx, wikiRequest(f, "two", edit))
		requireErrorDetail(t, err, "device_reference_unavailable")
		edit.Edit.ComposerContent = &v1.ComposerContent{Parts: []*v1.ComposerPart{mention(first.Devices[0])}}
		if _, err := app.endpoints().RegenerateReply(ctx, wikiRequest(f, "two", edit)); err != nil {
			t.Fatal(err)
		}
		app.Devices.SetSSHEnabled(false)
		if page := search("", "", 3); len(page.Devices) != 0 {
			t.Fatalf("SSH is disabled: %v", page)
		}
		if _, err := app.endpoints().RegenerateReply(ctx, wikiRequest(f, "two", edit)); err != nil {
			t.Fatalf("retry of accepted edit: %v", err)
		}
	})
}
