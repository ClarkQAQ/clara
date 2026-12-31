package server

import (
	"net/http"
	"slices"
	"testing"
	"time"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/admin/cloud/api"
	relay "clara/internal/selected/models/cloud"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
)

func TestCodexLoginDraft(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		app, _ := setupBackupServer(t, db, 1)
		_, admin := registerBackupAccount(t, app, "admin@codex.test")
		_, member := registerBackupAccount(t, app, "member@codex.test")
		start := &v1.StartCodexLoginRequest{Method: "browser"}
		if _, err := app.endpoints().StartCodexLogin(ctx, preferenceRequest(start, member)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("non-admin start: %v", err)
		}
		login, err := app.endpoints().StartCodexLogin(ctx, preferenceRequest(start, admin))
		if err != nil || login.Msg.Status != "pending" || login.Msg.AuthorizationUrl == "" || login.Msg.DraftId == "" ||
			login.Msg.Interval <= 0 || login.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("start login: %v", err)
		}
		finish := &v1.FinishCodexLoginRequest{DraftId: login.Msg.DraftId}
		cancel := &v1.CancelCodexLoginRequest{DraftId: login.Msg.DraftId}
		if _, err := app.endpoints().FinishCodexLogin(ctx, preferenceRequest(finish, member)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("non-admin poll: %v", err)
		}
		if _, err := app.endpoints().CancelCodexLogin(ctx, preferenceRequest(cancel, member)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("non-admin cancel: %v", err)
		}
		poll, err := app.endpoints().FinishCodexLogin(ctx, preferenceRequest(finish, admin))
		if err != nil || poll.Msg.Status != "pending" || poll.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("poll login: %v", err)
		}
		finish.CallbackUrl = "http://localhost:1455/auth/callback?code=unused&state=wrong"
		if _, err := app.endpoints().FinishCodexLogin(ctx, preferenceRequest(finish, admin)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("invalid callback: %v", err)
		}
		if _, err := app.endpoints().CancelCodexLogin(ctx, preferenceRequest(cancel, admin)); err != nil {
			t.Fatal(err)
		}
		if _, err := app.endpoints().FinishCodexLogin(ctx, preferenceRequest(finish, admin)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("poll after cancellation: %v", err)
		}

		channel := &v1.ModelChannel{Name: "Codex", Kind: relay.ChannelKindCodex}
		catalog, err := app.endpoints().DiscoverChannelModels(ctx, preferenceRequest(&v1.DiscoverChannelModelsRequest{Channel: channel, Limit: 1}, admin))
		if err != nil || len(catalog.Msg.Models) != 1 || catalog.Msg.Total <= 1 || catalog.Msg.DiscoveryId == "" {
			t.Fatalf("discover before save: %v", err)
		}
		channel.Models = catalog.Msg.Models
		channel.Keys = []*v1.ModelChannelKey{{Name: "cancelled", Enabled: true, OauthDraft: login.Msg.DraftId}}
		if _, err := app.endpoints().PutModelChannel(ctx, preferenceRequest(&v1.PutModelChannelRequest{Channel: channel}, admin)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("save cancelled draft: %v", err)
		}
		list, err := app.endpoints().ListModelChannels(ctx, preferenceRequest(&v1.ListModelChannelsRequest{}, admin))
		if err != nil || len(list.Msg.Channels) != 0 {
			t.Fatalf("draft unexpectedly published: %v", err)
		}
	})
}

func TestCodexChannelBackupAndEdit(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		app, handler := setupBackupServer(t, db, 1)
		_, admin := registerBackupAccount(t, app, "admin@codex-backup.test")
		grant := relay.CodexAuthorization{
			AccountID: "account", Access: "fixture-access", Refresh: "fixture-refresh", ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
		}
		data, err := adminapi.EncodeBackupFile(adminapi.BackupFile{
			Format: adminapi.BackupFormat, Version: adminapi.BackupVersion, ExportedAt: time.Now(), BillingCurrency: "CNY",
			Channels: []relay.BackupChannel{{
				ID: "subscription", Kind: relay.ChannelKindCodex, Name: "Codex", Models: []string{"custom"}, Enabled: true,
				Keys:    []relay.BackupKey{{ID: "primary", Name: "Primary", Enabled: true, Codex: &grant}},
				Headers: []relay.BackupHeader{{Name: "X-Example", Value: "header"}},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		sections := []string{adminapi.BackupChannels}
		preview := readBackupTestPreview(t, backupUploadRequest(t, handler, "preview", admin, data, sections, false, ""), http.StatusOK, "")
		readBackupTestPreview(t, backupUploadRequest(t, handler, "import", admin, data, sections, false, preview.Fingerprint), http.StatusOK, "")

		list, err := app.endpoints().ListModelChannels(ctx, preferenceRequest(&v1.ListModelChannelsRequest{}, admin))
		if err != nil || len(list.Msg.Channels) != 1 || len(list.Msg.Channels[0].Keys) != 1 {
			t.Fatalf("list restored channels: %v", err)
		}
		channel := list.Msg.Channels[0]
		key := channel.Keys[0]
		if channel.Kind != relay.ChannelKindCodex || channel.Endpoint != relay.CodexEndpoint || !slices.Equal(channel.Protocols, []string{"responses"}) ||
			key.Id != "primary" || key.AccountId != grant.AccountID || key.ExpiresAt != grant.ExpiresAt || key.OauthDraft != "" || key.Secret != nil || key.ReauthRequired {
			t.Fatal("unexpected subscription metadata")
		}
		values, err := app.endpoints().RevealModelChannelValues(ctx, preferenceRequest(&v1.RevealModelChannelValuesRequest{ChannelId: channel.Id}, admin))
		if err != nil || len(values.Msg.Keys) != 0 || values.Msg.Headers["X-Example"] != "header" {
			t.Fatalf("unexpected revealed values: %v", err)
		}
		request := &v1.RevealModelChannelValueRequest{ChannelId: channel.Id, Field: &v1.RevealModelChannelValueRequest_KeyId{KeyId: key.Id}}
		if _, err := app.endpoints().RevealModelChannelValue(ctx, preferenceRequest(request, admin)); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("unexpected subscription reveal result: %v", err)
		}

		key.Name, key.AccountId, key.ExpiresAt, key.ReauthRequired = "Renamed", "ignored", 0, true
		saved, err := app.endpoints().PutModelChannel(ctx, preferenceRequest(&v1.PutModelChannelRequest{Channel: channel}, admin))
		if err != nil || saved.Msg.Channel.Keys[0].AccountId != grant.AccountID || saved.Msg.Channel.Keys[0].ReauthRequired {
			t.Fatalf("edit replaced saved authorization: %v", err)
		}
		options, err := app.endpoints().ListRoutingOptions(ctx, preferenceRequest(&v1.ListRoutingOptionsRequest{Kind: "keys", Id: channel.Id}, admin))
		if err != nil || len(options.Msg.Options) != 2 || options.Msg.Options[0].LabelKind != "all_enabled_keys" ||
			options.Msg.Options[1].Value != key.Id || options.Msg.Options[1].Label != key.Name {
			t.Fatalf("routing choices after edit: %v", err)
		}
		response := backupPost(t, handler, "export", admin, "application/json", []byte(`{"sections":["model_channels"]}`))
		exported, err := adminapi.DecodeBackupFile(response.Body.Bytes())
		if err != nil || len(exported.Channels) != 1 || len(exported.Channels[0].Keys) != 1 {
			t.Fatalf("export edited subscription: %v", err)
		}
		entry := exported.Channels[0].Keys[0]
		if entry.ID != key.Id || entry.Secret != "" || entry.Codex == nil || *entry.Codex != grant {
			t.Fatal("backup lost subscription identity or credentials")
		}

		// A credential rotation alone must invalidate a pending overwrite preview.
		before := readBackupTestPreview(t, backupUploadRequest(t, handler, "preview", admin, data, sections, true, ""), http.StatusOK, "")
		entry.Codex.Access = "rotated-access"
		entry.Codex.Refresh = "rotated-refresh"
		rotated, err := adminapi.EncodeBackupFile(exported)
		if err != nil {
			t.Fatal(err)
		}
		rotation := readBackupTestPreview(t, backupUploadRequest(t, handler, "preview", admin, rotated, sections, true, ""), http.StatusOK, "")
		readBackupTestPreview(t, backupUploadRequest(t, handler, "import", admin, rotated, sections, true, rotation.Fingerprint), http.StatusOK, "")
		readBackupTestPreview(t, backupUploadRequest(t, handler, "import", admin, data, sections, true, before.Fingerprint), http.StatusConflict, "backup_changed")
	})
}
