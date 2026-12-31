package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/auditentry"
	"clara/internal/apperror"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	"clara/internal/selected/admin/cloud/api"
	audit "clara/internal/selected/audit/cloud"
	billing "clara/internal/selected/billing/cloud"
	"clara/internal/selected/containers/cloud/control"
	"clara/internal/selected/containers/cloud/spec"
	device "clara/internal/selected/devices/cloud"
	relay "clara/internal/selected/models/cloud"
	requestlog "clara/internal/selected/observability/cloud"
	runtimesettings "clara/internal/selected/settings/cloud"
	blob "clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/postgresfixture"
	"entgo.io/ent/dialect"
	"google.golang.org/protobuf/proto"
)

func setupBackupServer(t *testing.T, db *store.Store, keyByte byte) (*Server, http.Handler) {
	t.Helper()
	ctx := t.Context()
	settings, err := runtimesettings.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", BillingCurrency: "CNY",
		SecretsConfigKey: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{keyByte}, 32))}
	objects, err := blob.New(ctx, db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	objects.UseRuntimeSettings(settings)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	authentication := auth.Service{DB: db, Config: cfg, Settings: settings, Blobs: objects}
	routing, err := relay.New(db, authentication, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(routing.Close)
	app := &Server{Context: Context{Auth: authentication, Blobs: objects, Relay: routing, Log: logger, Devices: &device.Service{DB: db}}}
	return app, app.Handler(cfg)
}

func backupPost(t *testing.T, handler http.Handler, path, token, contentType string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/admin/backup/"+path, bytes.NewReader(body))
	request.Header.Set("Content-Type", contentType)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func backupUploadRequest(t *testing.T, handler http.Handler, path, token string, file []byte, sections []string, overwrite bool, fingerprint string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "backup.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(file); err != nil {
		t.Fatal(err)
	}
	if sections != nil {
		data, err := json.Marshal(sections)
		if err != nil {
			t.Fatal(err)
		}
		if err := form.WriteField("sections", string(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.WriteField("overwrite", strconv.FormatBool(overwrite)); err != nil {
		t.Fatal(err)
	}
	if fingerprint != "" {
		if err := form.WriteField("fingerprint", fingerprint); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	return backupPost(t, handler, path, token, form.FormDataContentType(), body.Bytes())
}

func readBackupTestPreview(t *testing.T, response *httptest.ResponseRecorder, status int, reason string) adminapi.BackupPreview {
	t.Helper()
	if response.Code != status || response.Header().Get(apperror.HTTPCodeHeader) != reason {
		t.Fatalf("backup response = %d / %q: %s", response.Code, response.Header().Get(apperror.HTTPCodeHeader), response.Body)
	}
	var preview adminapi.BackupPreview
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	return preview
}

func registerBackupAccount(t *testing.T, server *Server, email string) (*ent.Account, string) {
	t.Helper()
	account, err := server.Auth.Register(t.Context(), email, "backup-test-password")
	if err != nil {
		t.Fatal(err)
	}
	token, err := server.Auth.Issue(t.Context(), account.ID)
	if err != nil {
		t.Fatal(err)
	}
	return account, token
}

func TestAdminBackupRoundTrip(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, sourceDB *store.Store) {
		ctx := t.Context()
		source, from := setupBackupServer(t, sourceDB, 1)
		sourceAdmin, sourceToken := registerBackupAccount(t, source, "admin@backup.test")
		member, memberToken := registerBackupAccount(t, source, "member@backup.test")
		actor := audit.Actor{Identity: sourceAdmin.ID}
		credential := "backup-channel-secret"
		channel, err := source.Relay.PutChannel(ctx, actor, relay.Channel{
			Name: "upstream", Endpoint: "https://example.test/v1", Protocols: []string{"responses"}, Models: []string{"base"}, Enabled: true,
			Keys:       []relay.Key{{ID: "key-1", Name: "key", Enabled: true, Secret: &credential}},
			Headers:    []relay.Header{{Name: "X-Test-Key", Value: proto.String("backup-header-value")}},
			Parameters: proto.String(`{"service_tier":"default"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := source.Relay.PutModel(ctx, actor, relay.Model{ID: "model", APIEnabled: true, Limits: runtimesettings.ModelLimits{ImageEdge: 2200},
			AllRequestsPrompt: "All requests", AgentPrompt: "Agent\nonly",
			Candidates: []relay.Candidate{{ChannelID: channel.ID, Model: "base"}}, ActiveKeyID: "key-1",
			Price: &relay.Price{Input: "1", Output: "2"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := source.Auth.Settings.Update(ctx, actor, 0, func(value *runtimesettings.Values) error {
			value.Account.SSHEnabled = true
			value.Agent.MaxConcurrentTurns = 13
			value.Overrides.PDFBytes = 64 << 20
			value.Overrides.ToolTimeout = 13 * time.Minute
			value.Overrides.ZipBytes = 12 << 30
			value.Overrides.TreeBytes = 20 << 30
			value.Overrides.TreeEntries = 120000
			value.Agent.TickEnabled = false
			value.Agent.TickInterval = 45 * time.Minute
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		doc, err := source.endpoints().PutToolChannel(ctx, preferenceRequest(&v1.PutToolChannelRequest{Channel: &v1.ToolChannel{Name: "ocr", Kind: "document", LimitOverrides: map[string]int64{"ocr_pages": 23}, Provider: "deepseek", Enabled: true, Secret: proto.String("backup-ocr-key"), Price: "1.5"}}, sourceToken))
		if err != nil {
			t.Fatal(err)
		}
		asr, err := source.endpoints().PutToolChannel(ctx, preferenceRequest(&v1.PutToolChannelRequest{Channel: &v1.ToolChannel{Name: "asr", Kind: "asr", Provider: "deepseek", Enabled: true, Secret: proto.String("backup-asr-key"), Price: "2.5"}}, sourceToken))
		if err != nil {
			t.Fatal(err)
		}
		tts, err := source.endpoints().PutToolChannel(ctx, preferenceRequest(&v1.PutToolChannelRequest{Channel: &v1.ToolChannel{
			Name: "audio", Kind: "speech", Provider: "audiocpp", Enabled: true, Endpoint: "http://localhost:8081", Model: "voice",
			Voice: &v1.RuntimeSpeechSettings{SampleRate: 22050, Channels: 1, Voices: []*v1.RuntimeSpeechVoice{
				{Alias: "builtin", Id: "shared", Builtin: true}, {Alias: "preset", Id: "shared"}, {Alias: "default"},
			}},
		}}, sourceToken))
		if err != nil {
			t.Fatal(err)
		}
		maps, err := source.endpoints().PutToolChannel(ctx, preferenceRequest(&v1.PutToolChannelRequest{Channel: &v1.ToolChannel{
			Name: "地图", Kind: "mcp", Provider: "mcp", Enabled: true, Endpoint: "https://maps.example.test/mcp/", McpTransport: "sse", Price: "5",
			McpHeaders: &v1.MCPHeaders{Values: map[string]string{"X-Token": "backup-mcp-key"}},
			McpTools:   []*v1.MCPTool{{Name: "route", Price: "0", ReadOnly: true, Enabled: true, InputSchemaJson: `{"type":"object"}`}},
		}}, sourceToken))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := source.endpoints().BillingService().SaveCatalog(ctx, actor, 0, billing.Settings{
			DefaultTierID: "welcome",
			Tiers: []billing.Tier{
				{ID: "welcome", Name: "Welcome", NoExpiration: true, Unlimited: true, Rights: billing.Rights{
					Document: billing.ToolRight{ChannelID: doc.Msg.Channel.Id}, ASR: &billing.ToolRight{ChannelID: asr.Msg.Channel.Id},
					Speech: billing.ToolRight{ChannelID: tts.Msg.Channel.Id}, MCPChannelIDs: []string{maps.Msg.Channel.Id},
				}},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := source.endpoints().SetLogRetention(ctx, preferenceRequest(&v1.SetLogRetentionRequest{RequestDays: proto.Int32(1), AuditDays: proto.Int32(1)}, sourceToken)); err != nil {
			t.Fatal(err)
		}

		const selectAll = `{"sections":["accounts","model_channels","models","tool_channels","runtime_settings","billing_catalog","log_retention"]}`
		for token, want := range map[string]int{"": http.StatusUnauthorized, memberToken: http.StatusForbidden} {
			response := backupPost(t, from, "export", token, "application/json", []byte(selectAll))
			if response.Code != want {
				t.Fatalf("export authorized incorrectly = %d, want %d", response.Code, want)
			}
		}
		response := backupPost(t, from, "export", sourceToken, "application/json", []byte(selectAll))
		if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "private, no-store" ||
			!strings.HasPrefix(response.Header().Get("Content-Disposition"), `attachment; filename="clara-cloud-backup-`) {
			t.Fatalf("download = %d, %v", response.Code, response.Header())
		}
		data := response.Body.Bytes()
		file, err := adminapi.DecodeBackupFile(data)
		if err != nil || !slices.Equal(file.Available(), adminapi.BackupSections) {
			t.Fatalf("decode export = %v, %v", file.Available(), err)
		}
		if len(file.Tools) != 4 || len(file.Channels) != 1 || file.Channels[0].Keys[0].Secret != credential || file.Channels[0].Headers[0].Value != "backup-header-value" ||
			bytes.Contains(data, []byte(sourceToken)) || bytes.Contains(data, []byte(source.Auth.Config.SecretsConfigKey)) {
			t.Fatal("backup did not preserve the selected credential values or included deployment credentials")
		}
		if bytes.Contains(data, []byte(`"tools":`)) {
			t.Fatal("export included legacy tool switches")
		}

		targetCfg := store.Config{DataRoot: t.TempDir()}
		if sourceDB.Dialect() == dialect.Postgres {
			targetCfg.DatabaseURL = postgresfixture.DSN(t)
		}
		targetDB, err := store.Initialize(ctx, targetCfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = targetDB.Close() })
		target, to := setupBackupServer(t, targetDB, 2)
		targetAdmin, targetToken := registerBackupAccount(t, target, sourceAdmin.Email)
		logs := requestlog.New(targetDB)
		oldRequest, err := logs.Start(ctx, targetAdmin.ID, "old", "responses", 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := logs.Finish(ctx, oldRequest, "succeeded", 200, nil, nil); err != nil {
			t.Fatal(err)
		}
		if err := targetDB.RequestLog.UpdateOneID(oldRequest).SetCreatedAt(time.Now().Add(-72 * time.Hour).UnixMilli()).Exec(ctx); err != nil {
			t.Fatal(err)
		}

		catalogOnly := []string{adminapi.BackupCatalog}
		missing := readBackupTestPreview(t, backupUploadRequest(t, to, "preview", targetToken, data, catalogOnly, false, ""), http.StatusOK, "")
		if len(missing.Issues) != 1 || !missing.Issues[0].Blocking || missing.Issues[0].Reason != "billing_tool_channel_invalid" {
			t.Fatalf("missing tool channel preview = %+v", missing)
		}

		modelsOnly := []string{adminapi.BackupModels}
		blocked := readBackupTestPreview(t, backupUploadRequest(t, to, "preview", targetToken, data, modelsOnly, false, ""), http.StatusOK, "")
		if len(blocked.Issues) != 1 || !blocked.Issues[0].Blocking || blocked.Issues[0].Reason != "backup_model_channel_missing" {
			t.Fatalf("missing dependency preview = %+v", blocked)
		}
		readBackupTestPreview(t, backupUploadRequest(t, to, "import", targetToken, data, modelsOnly, false, blocked.Fingerprint), http.StatusConflict, "backup_blocked")

		preview := readBackupTestPreview(t, backupUploadRequest(t, to, "preview", targetToken, data, nil, true, ""), http.StatusOK, "")
		if !slices.Equal(preview.Available, adminapi.BackupSections) || preview.Sections[0].Created != 1 || preview.Sections[0].Skipped != 1 ||
			len(preview.Issues) != 1 || preview.Issues[0].Reason != "account_backup_email_conflict" {
			t.Fatalf("unexpected account preview = %+v", preview)
		}
		if _, err := target.Auth.Settings.Update(ctx, audit.Actor{Identity: targetAdmin.ID}, 0, func(value *runtimesettings.Values) error {
			value.Agent.MaxConcurrentTurns = 3
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		stale := readBackupTestPreview(t, backupUploadRequest(t, to, "import", targetToken, data, adminapi.BackupSections, true, preview.Fingerprint), http.StatusConflict, "backup_changed")
		if stale.Fingerprint == preview.Fingerprint {
			t.Fatal("preview fingerprint did not change after settings change")
		}
		failAudit := true
		targetDB.AuditEntry.Use(func(next ent.Mutator) ent.Mutator {
			return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
				if action, _ := mutation.Field(auditentry.FieldAction); failAudit && action == "backup.import" {
					return nil, errors.New("injected audit write failure")
				}
				return next.Mutate(ctx, mutation)
			})
		})
		failed := backupUploadRequest(t, to, "import", targetToken, data, adminapi.BackupSections, true, stale.Fingerprint)
		if failed.Code != http.StatusInternalServerError {
			t.Fatalf("injected failure = %d: %s", failed.Code, failed.Body)
		}
		if _, err := targetDB.Account.Get(ctx, member.ID); !ent.IsNotFound(err) || target.Auth.Settings.Agent().MaxConcurrentTurns != 3 || target.Devices.SSHEnabled() {
			t.Fatalf("failed import published accounts or settings: %v", err)
		}
		if exists, err := targetDB.BillingSubscription.Query().Exist(ctx); err != nil || exists {
			t.Fatalf("failed import kept a subscription: %v, %v", exists, err)
		}
		if _, err := targetDB.ModelChannel.Get(ctx, channel.ID); !ent.IsNotFound(err) {
			t.Fatalf("failed import published a channel: %v", err)
		}
		if _, err := targetDB.RequestLog.Get(ctx, oldRequest); err != nil {
			t.Fatalf("failed import pruned the log: %v", err)
		}
		failAudit = false
		restored := readBackupTestPreview(t, backupUploadRequest(t, to, "import", targetToken, data, adminapi.BackupSections, true, stale.Fingerprint), http.StatusOK, "")
		tools, err := target.endpoints().ToolChannelService()
		if err != nil {
			t.Fatal(err)
		}
		models, err := target.endpoints().ListManagedModels(ctx, preferenceRequest(&v1.ListManagedModelsRequest{}, targetToken))
		if err != nil || len(models.Msg.Models) != 1 || models.Msg.Models[0].LimitOverrides["image_edge"] != 2200 {
			t.Fatalf("model image settings not restored: %v, %v", models, err)
		}
		if model := models.Msg.Models[0]; model.AllRequestsPrompt != "All requests" || model.AgentPrompt != "Agent\nonly" {
			t.Fatalf("model prompts not restored: %v", model)
		}
		mapsChannel, route, err := tools.ResolveMCP(ctx, member.ID, maps.Msg.Channel.Id, "route")
		if err != nil || mapsChannel.Secret != `{"X-Token":"backup-mcp-key"}` || mapsChannel.MCPTransport != "sse" || mapsChannel.Endpoint != maps.Msg.Channel.Endpoint || route.Price != "0" || !route.ReadOnly {
			t.Fatalf("MCP channel not restored: %v", err)
		}
		recovered, err := tools.Resolve(ctx, targetAdmin.ID, "document")
		if err != nil || recovered.Secret != "backup-ocr-key" || recovered.Price != "1.5" || recovered.Limits.OCRPages != 23 {
			t.Fatalf("tool channel not restored: %v", err)
		}
		if c, err := tools.Resolve(ctx, targetAdmin.ID, "asr"); err != nil || c.Secret != "backup-asr-key" || c.Price != "2.5" {
			t.Fatalf("ASR channel not restored: %v", err)
		}
		if c, err := tools.Resolve(ctx, member.ID, "speech"); err != nil || c.Model != "voice" || c.Voice.SampleRate != 22050 ||
			c.Voice.Channels != 1 || len(c.Voice.Voices) != 3 || !c.Voice.Voices[0].Builtin || c.Voice.Voices[1].Builtin || c.Voice.Voices[2].ID != "" {
			t.Fatalf("audio.cpp channel not restored: %+v, %v", c, err)
		}
		if ch, err := tools.Resolve(ctx, member.ID, "asr"); err != nil || ch.ID != asr.Msg.Channel.Id {
			t.Fatalf("default ASR channel was not restored: %v", err)
		}

		catalogPreview := readBackupTestPreview(t, backupUploadRequest(t, to, "preview", targetToken, data, catalogOnly, false, ""), http.StatusOK, "")
		if len(catalogPreview.Issues) > 0 {
			t.Fatalf("unexpected catalog issues: %+v", catalogPreview.Issues)
		}
		recovered.Price = "2"
		if _, err := tools.Put(ctx, audit.Actor{Identity: targetAdmin.ID}, recovered, nil); err != nil {
			t.Fatal(err)
		}
		readBackupTestPreview(t, backupUploadRequest(t, to, "import", targetToken, data, catalogOnly, false, catalogPreview.Fingerprint), http.StatusConflict, "backup_changed")

		if l := target.Blobs.Limits(); l.ZipBytes != 12<<30 || l.TreeBytes != 20<<30 || l.TreeEntries != 120000 {
			t.Fatalf("archive limits: %+v", l)
		}
		if target.Blobs.FileLimit("pdf") != 64<<20 || target.Auth.Settings.Limits().ToolTimeout != 13*time.Minute {
			t.Fatal("import did not apply inherited and explicit limits")
		}
		if restored.Reauthenticate || target.Auth.Settings.Agent() != source.Auth.Settings.Agent() || !target.Devices.SSHEnabled() {
			t.Fatalf("successful import did not publish settings or kept wrong authentication state: %+v", restored)
		}
		if value, err := target.Auth.Login(ctx, member.Email, "backup-test-password"); err != nil || value.ID != member.ID {
			t.Fatalf("restored account cannot sign in: %v", err)
		}
		if value, err := target.endpoints().BillingService().Overview(ctx, member.ID); err != nil || value.Subscription != nil ||
			value.DefaultPlan == nil || value.DefaultPlan.TierID != "welcome" || !value.DefaultPlan.Unlimited {
			t.Fatalf("restored account did not receive restored default tier: %+v, %v", value, err)
		}
		if _, err := target.Blobs.Scope(blob.Instructions).Read(ctx, member.ID, blob.InstructionsPath); err != nil {
			t.Fatalf("restored account is missing default instructions: %v", err)
		}
		if _, err := targetDB.RequestLog.Get(ctx, oldRequest); !ent.IsNotFound(err) {
			t.Fatalf("updated retention did not prune the old log: %v", err)
		}
		result, err := target.endpoints().RevealModelChannelValue(ctx, preferenceRequest(&v1.RevealModelChannelValueRequest{ChannelId: channel.ID,
			Field: &v1.RevealModelChannelValueRequest_KeyId{KeyId: "key-1"}}, targetToken))
		if err != nil || result.Msg.Value != credential {
			t.Fatalf("target key cannot decrypt the restored channel: %v", err)
		}
		for _, check := range []struct {
			db     *store.Store
			action string
		}{{sourceDB, "backup.export"}, {targetDB, "backup.import"}} {
			entry, err := check.db.AuditEntry.Query().Where(auditentry.ActionEQ(check.action)).Only(ctx)
			if err != nil || bytes.Contains(entry.DetailsJSON, []byte(credential)) || bytes.Contains(entry.DetailsJSON, []byte(member.Email)) ||
				len(entry.BeforeJSON)+len(entry.AfterJSON) != 0 {
				t.Fatalf("backup audit includes unexpected data: %v", err)
			}
		}
		for _, section := range adminapi.BackupSections {
			t.Run(section, func(t *testing.T) {
				selected := []string{section}
				body, err := json.Marshal(map[string][]string{"sections": selected})
				if err != nil {
					t.Fatal(err)
				}
				export := func(handler http.Handler, token string) []byte {
					t.Helper()
					response := backupPost(t, handler, "export", token, "application/json", body)
					file, err := adminapi.DecodeBackupFile(response.Body.Bytes())
					if response.Code != http.StatusOK || err != nil || !slices.Equal(file.Available(), selected) {
						t.Fatalf("single-section export: status %d, sections %v, %v", response.Code, file.Available(), err)
					}
					return response.Body.Bytes()
				}
				data := export(from, sourceToken)
				preview := readBackupTestPreview(t, backupUploadRequest(t, to, "preview", targetToken, data, selected, false, ""), http.StatusOK, "")
				readBackupTestPreview(t, backupUploadRequest(t, to, "import", targetToken, data, selected, false, preview.Fingerprint), http.StatusOK, "")
				export(to, targetToken)
			})
		}
		if err := targetDB.Close(); err != nil {
			t.Fatal(err)
		}
		reopened, err := store.Initialize(ctx, targetCfg)
		if err != nil {
			t.Fatal(err)
		}
		defer reopened.Close()
		settings, err := runtimesettings.Open(ctx, reopened)
		if err != nil {
			t.Fatal(err)
		}
		if settings.Agent() != source.Auth.Settings.Agent() || settings.Limits().PDFBytes != 64<<20 {
			t.Fatal("restart changed imported settings")
		}
		files, err := blob.New(ctx, reopened, target.Auth.Config)
		if err != nil {
			t.Fatal(err)
		}
		files.UseRuntimeSettings(settings)
		authAfterRestart := auth.Service{DB: reopened, Settings: settings, Config: target.Auth.Config, Blobs: files}
		if restored, err := authAfterRestart.Login(ctx, member.Email, "backup-test-password"); err != nil || restored.ID != member.ID {
			t.Fatalf("imported account after restart: %v", err)
		}
		if _, err := files.Scope(blob.Instructions).Read(ctx, member.ID, blob.InstructionsPath); err != nil {
			t.Fatalf("restored instructions after restart: %v", err)
		}
	})
}

func TestAdminAccountsOnlyBackupDefaultSubscription(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		app, handler := setupBackupServer(t, db, 3)
		admin, token := registerBackupAccount(t, app, "admin@backup-default.test")
		existing, _ := registerBackupAccount(t, app, "existing@backup-default.test")
		const importedID = "imported-account"
		data, err := adminapi.EncodeBackupFile(adminapi.BackupFile{
			Format: adminapi.BackupFormat, Version: adminapi.BackupVersion, ExportedAt: time.Now(), BillingCurrency: "CNY",
			Accounts: []auth.BackupAccount{
				{ID: importedID, Email: "imported@backup-default.test", CreatedAt: 1, PasswordHash: existing.PasswordHash},
				{ID: existing.ID, Email: existing.Email, CreatedAt: existing.CreatedAt, PasswordHash: existing.PasswordHash, DisplayName: "Restored"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		actor := audit.Actor{Identity: admin.ID}
		catalog := billing.Settings{DefaultTierID: "local", Tiers: []billing.Tier{
			{ID: "local", Name: "Local", DefaultDuration: time.Hour, Unlimited: true},
			{ID: "other", Name: "Other", DefaultDuration: time.Hour, Unlimited: true},
		}}
		save := func() {
			t.Helper()
			var err error
			catalog, err = app.endpoints().BillingService().SaveCatalog(ctx, actor, catalog.Revision, catalog)
			if err != nil {
				t.Fatal(err)
			}
		}
		save()
		sections := []string{adminapi.BackupAccounts}
		preview := func() adminapi.BackupPreview {
			t.Helper()
			return readBackupTestPreview(t, backupUploadRequest(t, handler, "preview", token, data, sections, true, ""), http.StatusOK, "")
		}
		before := preview()
		if before.Sections[0].Created != 1 || before.Sections[0].Updated != 1 {
			t.Fatalf("unexpected accounts-only preview: %+v", before)
		}
		catalog.Tiers[1].DefaultDuration = 2 * time.Hour
		save()
		if unchanged := preview(); unchanged.Fingerprint != before.Fingerprint {
			t.Fatal("unrelated settings changed the preview fingerprint")
		}
		catalog.Tiers[0].DefaultDuration = 2 * time.Hour
		save()
		readBackupTestPreview(t, backupUploadRequest(t, handler, "import", token, data, sections, true, before.Fingerprint), http.StatusOK, "")

		value, err := app.endpoints().BillingService().Overview(ctx, importedID)
		if err != nil || value.Subscription != nil || value.DefaultPlan == nil || value.DefaultPlan.TierID != "local" {
			t.Fatalf("imported account default plan = %+v, %v", value, err)
		}
		if updated, err := db.Account.Get(ctx, existing.ID); err != nil || updated.DisplayName != "Restored" {
			t.Fatalf("existing account was not overwritten: %v, %v", updated, err)
		}
		if value, err := app.endpoints().BillingService().Overview(ctx, existing.ID); err != nil || value.Subscription != nil {
			t.Fatalf("account overwrite assigned a subscription: %+v, %v", value.Subscription, err)
		}
	})
}

func TestAdminBackupContainerNodes(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		app, handler := setupBackupServer(t, db, 3)
		_, token := registerBackupAccount(t, app, "admin@backup-nodes.test")
		sections := []string{adminapi.BackupCatalog}
		file := adminapi.BackupFile{
			Format: adminapi.BackupFormat, Version: adminapi.BackupVersion, ExportedAt: time.Now(), BillingCurrency: "CNY",
			Catalog: &billing.Settings{Tiers: []billing.Tier{{
				ID: "dev", Name: "Dev", Unlimited: true, NoExpiration: true,
				Containers: spec.Policy{Count: 1, CPUs: 1, MemoryMiB: 256, DiskMiB: 512},
			}}},
		}
		preview := func(ids ...string) ([]byte, adminapi.BackupPreview) {
			t.Helper()
			file.Catalog.Tiers[0].Containers.NodeIDs = ids
			data, err := adminapi.EncodeBackupFile(file)
			if err != nil {
				t.Fatal(err)
			}
			return data, readBackupTestPreview(t, backupUploadRequest(t, handler, "preview", token, data, sections, false, ""), http.StatusOK, "")
		}
		for _, ids := range [][]string{nil, {"worker"}} {
			data, result := preview(ids...)
			if len(result.Issues) != 1 || !result.Issues[0].Blocking || result.Issues[0].Reason != "container_invalid_target" {
				t.Fatalf("preview with nodes %v: %+v", ids, result)
			}
			readBackupTestPreview(t, backupUploadRequest(t, handler, "import", token, data, sections, false, result.Fingerprint), http.StatusConflict, "backup_blocked")
		}
		if err := control.New(db).Apply(t.Context(), func(st *spec.State) error {
			st.Nodes["worker"] = &spec.Node{ID: "worker"}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		data, result := preview("worker")
		if len(result.Issues) != 0 {
			t.Fatalf("configured node blocked: %+v", result.Issues)
		}
		readBackupTestPreview(t, backupUploadRequest(t, handler, "import", token, data, sections, false, result.Fingerprint), http.StatusOK, "")
	})
}

func TestAdminBackupFileValidation(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		app, handler := setupBackupServer(t, db, 3)
		_, token := registerBackupAccount(t, app, "admin@invalid-backup.test")
		_, member := registerBackupAccount(t, app, "member@invalid-backup.test")
		const backupMaxSize = 1 << 20
		settings := app.Auth.Settings.Current()
		settings.Storage.MaxFileBytes = backupMaxSize
		settings.Revision++
		app.Auth.Settings.PublishCommitted(settings)
		valid := []byte(`{"format":"clara-cloud-backup","version":1,"exported_at":"2026-12-06T00:00:00Z","accounts":[]}`)
		for _, path := range []string{"preview", "import"} {
			response := backupUploadRequest(t, handler, path, member, valid, nil, false, "")
			if response.Code != http.StatusForbidden {
				t.Fatalf("member %s = %d", path, response.Code)
			}
		}
		for _, check := range []struct {
			data     []byte
			sections []string
			status   int
			reason   string
		}{
			{[]byte(`{"format":"clara-cloud-backup","version":2}`), nil, http.StatusBadRequest, "backup_version_unsupported"},
			{[]byte(`{"format":"clara-cloud-backup","version":1,"version":2}`), nil, http.StatusBadRequest, "backup_invalid_file"},
			{[]byte(`{`), nil, http.StatusBadRequest, "backup_invalid_file"},
			{valid, []string{adminapi.BackupRuntime}, http.StatusBadRequest, "backup_invalid_selection"},
			{valid, []string{adminapi.BackupAccounts, adminapi.BackupAccounts}, http.StatusBadRequest, "backup_invalid_selection"},
			{make([]byte, backupMaxSize+1), nil, http.StatusRequestEntityTooLarge, "backup_too_large"},
		} {
			response := backupUploadRequest(t, handler, "preview", token, check.data, check.sections, false, "")
			if response.Code != check.status || response.Header().Get(apperror.HTTPCodeHeader) != check.reason {
				t.Errorf("status = %d, reason = %s, want %d and %s", response.Code, response.Header().Get(apperror.HTTPCodeHeader), check.status, check.reason)
			}
		}
		preview := readBackupTestPreview(t, backupUploadRequest(t, handler, "preview", token, valid, []string{adminapi.BackupAccounts}, false, ""), http.StatusOK, "")
		if len(preview.Sections) != 1 || preview.Sections[0] != (adminapi.BackupCounts{Section: adminapi.BackupAccounts}) {
			t.Fatalf("empty selected category was lost: %+v", preview.Sections)
		}
	})
}

func TestRuntimeLimitBackupInheritance(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		app, handler := setupBackupServer(t, db, 1)
		admin, token := registerBackupAccount(t, app, "admin@limits.test")
		initial := backupPost(t, handler, "export", token, "application/json", []byte(`{"sections":["runtime_settings"]}`))
		if initial.Code != http.StatusOK {
			t.Fatal(initial.Code)
		}
		data := initial.Body.Bytes()
		file, err := adminapi.DecodeBackupFile(data)
		if err != nil || file.Runtime.Overrides == nil || *file.Runtime.Overrides != (runtimesettings.Limits{}) {
			t.Fatalf("missing explicit empty overrides: %s, %v", data, err)
		}
		file.Runtime.Overrides = nil
		omitted, err := adminapi.EncodeBackupFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.Auth.Settings.Update(ctx, audit.Actor{Identity: admin.ID}, app.Auth.Settings.Current().Revision, func(v *runtimesettings.Values) error {
			v.Overrides.PDFBytes = 64 << 20
			v.Storage.MaxFileBytes = 32 << 20
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		restore := func(data []byte) {
			sections := []string{adminapi.BackupRuntime}
			preview := readBackupTestPreview(t, backupUploadRequest(t, handler, "preview", token, data, sections, true, ""), http.StatusOK, "")
			readBackupTestPreview(t, backupUploadRequest(t, handler, "import", token, data, sections, true, preview.Fingerprint), http.StatusOK, "")
		}
		restore(omitted)
		if app.Blobs.FileLimit("pdf") != 64<<20 || app.Blobs.MaxFileBytes() != 128<<20 {
			t.Fatal("omitted map lost the override")
		}
		legacy := bytes.Replace(data, []byte(`"limit_overrides":{}`), []byte(`"limit_overrides":{"ocr_timeout":1,"command_timeout":2,"upstream_header_timeout":3,"tool_timeout":120000000000}`), 1)
		restore(legacy)
		limits := app.Auth.Settings.Limits()
		if limits.ToolDefaults().OCRTimeout != 2*time.Minute || limits.ChannelDefaults().UpstreamHeaderTimeout != 10*time.Minute {
			t.Fatal("obsolete settings overrode current limits")
		}
		exported := backupPost(t, handler, "export", token, "application/json", []byte(`{"sections":["runtime_settings"]}`))
		if exported.Code != http.StatusOK || strings.Contains(exported.Body.String(), "ocr_timeout") || !strings.Contains(exported.Body.String(), "tool_timeout") {
			t.Fatalf("unexpected re-export: %s", exported.Body)
		}
		restore(data)
		if app.Blobs.FileLimit("pdf") != 128<<20 || app.Auth.Settings.Current().Overrides.PDFBytes != 0 {
			t.Fatal("restore failed to clear the override")
		}
	})
}

func TestAdminBackupRejectsRemovedFieldsBeforeSelection(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		app, handler := setupBackupServer(t, db, 3)
		_, token := registerBackupAccount(t, app, "admin@deprecated-backup.test")
		for _, field := range []string{
			`"runtime_settings":{"tools":{}}`,
			`"runtime_settings":{"speech":{}}`,
			`"runtime_settings":{"billing":{}}`,
			`"runtime_settings":{"account":{"session_ttl_ns":1}}`,
			`"runtime_settings":{"agent":{"quota_tokens_per_month":1}}`,
			`"runtime_settings":{"storage":{"quota_storage_bytes":1}}`,
			`"runtime_settings":{"limit_overrides":{"office_expanded_bytes":1}}`,
			`"runtime_settings":{"limit_overrides":{"wiki_bytes":1}}`,
			`"runtime_settings":{"limit_overrides":{"question_count":1}}`,
			`"runtime_settings":{"limit_overrides":{"question_options":1}}`,
			`"runtime_settings":{"limit_overrides":{"ocr_pages":1}}`,
			`"runtime_settings":{"limit_overrides":{"input_images":1}}`,
			`"billing_catalog":{"base":{}}`,
			`"billing_catalog":{"default_tier_id":"trial"}`,
			`"billing_catalog":{"tiers":[{"inherit_storage":false}]}`,
			`"billing_catalog":{"tiers":[{"rights":{"model_ids":[]}}]}`,
			`"billing_catalog":{"tiers":[{"rights":{"search":{"inherit":true}}}]}`,
		} {
			data := []byte(`{"format":"clara-cloud-backup","version":1,"exported_at":"2026-12-06T00:00:00Z","accounts":[],` + field + `}`)
			for _, path := range []string{"preview", "import"} {
				response := backupUploadRequest(t, handler, path, token, data, []string{adminapi.BackupAccounts}, true, "")
				if response.Code != http.StatusBadRequest || response.Header().Get(apperror.HTTPCodeHeader) != "backup_invalid_file" {
					t.Errorf("%s accepted %s: %d, %s", path, field, response.Code, response.Header().Get(apperror.HTTPCodeHeader))
				}
			}
		}
		if db.AuditEntry.Query().Where(auditentry.ActionEQ("backup.import")).ExistX(t.Context()) {
			t.Fatal("rejected backup committed an import")
		}
	})
}
