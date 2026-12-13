package server

import (
	"encoding/json"
	"errors"
	"io/fs"
	"reflect"
	"testing"
	"time"

	"clara/internal/agent"
	"clara/internal/audit"
	"clara/internal/auth"
	"clara/internal/billing"
	"clara/internal/blob"
	"clara/internal/config"
	"clara/internal/db/ent/auditentry"
	"clara/internal/db/ent/session"
	"clara/internal/db/entstore"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/runtimesettings"
	"clara/internal/speech"
	"clara/internal/testutil"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func TestRuntimeSettingsAuthorizeAndApply(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *entstore.Store) {
		ctx := t.Context()
		settings, err := runtimesettings.Open(ctx, database)
		if err != nil {
			t.Fatal(err)
		}
		cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", SecretsConfigKey: testutil.SecretsConfigKey, SpeechHTTPURL: "http://127.0.0.1:8137"}
		objects, err := blob.New(ctx, database, cfg)
		if err != nil {
			t.Fatal(err)
		}
		objects.UseRuntimeSettings(settings)
		agents := agent.New(database, objects, nil, nil, 1, nil)
		agents.Settings = settings
		agents.SpeechRuntime = speech.NewRuntime(settings, cfg.SpeechHTTPURL, "")
		t.Cleanup(agents.SpeechRuntime.Close)
		app := &Server{Auth: auth.Service{DB: database, Config: cfg, Settings: settings}, Blobs: objects, Agents: agents}
		admin, err := app.Auth.Register(ctx, "first@settings.test", "fixture-password")
		if err != nil || !admin.Admin {
			t.Fatalf("first account = %v, error = %v", admin, err)
		}
		member, err := app.Auth.Register(ctx, "second@settings.test", "fixture-password")
		if err != nil || member.Admin {
			t.Fatalf("second account = %v, error = %v", member, err)
		}
		adminToken, err := app.Auth.Issue(ctx, admin.ID)
		if err != nil {
			t.Fatal(err)
		}
		memberToken, err := app.Auth.Issue(ctx, member.ID)
		if err != nil {
			t.Fatal(err)
		}
		get := &v1.GetRuntimeSettingsRequest{}
		beforeSave, err := app.GetRuntimeSettings(ctx, preferenceRequest(get, adminToken))
		if err != nil {
			t.Fatal(err)
		}
		change := &v1.UpdateRuntimeSettingsRequest{
			Revision: beforeSave.Msg.Settings.Revision,
			Group:    &v1.UpdateRuntimeSettingsRequest_Account{Account: &v1.RuntimeAccountSettings{SessionTtl: "2h"}},
		}
		if _, err := app.GetRuntimeSettings(ctx, connect.NewRequest(get)); connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Fatalf("anonymous read: %v", err)
		}
		if _, err := app.GetRuntimeSettings(ctx, preferenceRequest(get, memberToken)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("member read: %v", err)
		}
		if _, err := app.UpdateRuntimeSettings(ctx, preferenceRequest(change, memberToken)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("member write: %v", err)
		}
		accountSaved, err := app.UpdateRuntimeSettings(ctx, preferenceRequest(change, adminToken))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.UpdateRuntimeSettings(ctx, preferenceRequest(change, adminToken)); connect.CodeOf(err) != connect.CodeAborted {
			t.Fatalf("stale write: %v", err)
		}
		methods, err := app.GetAuthMethods(ctx, connect.NewRequest(&v1.GetAuthMethodsRequest{}))
		if err != nil || methods.Msg.Registration {
			t.Fatalf("password registration abilities: %v, %v", methods, err)
		}
		if _, err := app.Auth.Register(ctx, "closed@settings.test", "fixture-password"); !errors.Is(err, auth.ErrRegistration) {
			t.Fatalf("registration after closing: %v", err)
		}
		now := time.Now()
		if _, err := app.Auth.Issue(ctx, member.ID); err != nil {
			t.Fatal(err)
		}
		sessions, err := database.Session.Query().Where(session.AccountIDEQ(member.ID)).Order(session.ByExpiresAt()).All(ctx)
		if err != nil || len(sessions) != 2 {
			t.Fatalf("sessions = %v, error = %v", sessions, err)
		}
		expiryDelta := time.UnixMilli(sessions[0].ExpiresAt).Sub(now)
		if expiryDelta < 119*time.Minute || expiryDelta > 121*time.Minute || sessions[1].ExpiresAt < now.Add(29*24*time.Hour).UnixMilli() {
			t.Fatalf("updated and original session deadlines: %v", sessions)
		}
		storageChange := &v1.UpdateRuntimeSettingsRequest{
			Revision: accountSaved.Msg.Settings.Revision,
			Group: &v1.UpdateRuntimeSettingsRequest_Storage{Storage: &v1.RuntimeStorageSettings{
				MaxFileBytes: 4, TrashRetention: "1h",
			}},
		}
		storageSaved, err := app.UpdateRuntimeSettings(ctx, preferenceRequest(storageChange, adminToken))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.billingService().SaveCatalog(ctx, audit.Actor{Identity: admin.ID}, 0, billing.Settings{Base: billing.Rights{PersonalAgent: true, StorageBytes: 6}}); err != nil {
			t.Fatal(err)
		}
		if err := objects.Write(ctx, member.ID, "/oversize", []byte("12345"), 0600, true, false); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("oversize upload: %v", err)
		}
		if err := objects.Write(ctx, member.ID, "/one", []byte("1234"), 0600, true, false); err != nil {
			t.Fatal(err)
		}
		if err := objects.Write(ctx, member.ID, "/two", []byte("5678"), 0600, true, false); !errors.Is(err, blob.ErrQuota) {
			t.Fatalf("storage quota: %v", err)
		}
		usage, err := app.GetUsage(ctx, preferenceRequest(&v1.GetUsageRequest{}, memberToken))
		if err != nil || usage.Msg.StorageQuota != 6 || usage.Msg.StorageBytes != 4 {
			t.Fatalf("usage = %v, error = %v", usage, err)
		}
		speechChange := &v1.UpdateRuntimeSettingsRequest{
			Revision: storageSaved.Msg.Settings.Revision,
			Group: &v1.UpdateRuntimeSettingsRequest_Speech{Speech: &v1.RuntimeSpeechSettings{
				Voices: []*v1.RuntimeSpeechVoice{{Alias: "\u6e29\u6696", Id: "warm_voice"}}, DefaultVoice: "\u6e29\u6696",
				Instruction: "Read aloud.", CfgScale: 1, Seed: 42, RequestTimeout: "2s", MaxAudioBytes: 1024,
			}},
		}
		if _, err := app.UpdateRuntimeSettings(ctx, preferenceRequest(speechChange, adminToken)); err != nil {
			t.Fatal(err)
		}
		if err := database.Account.UpdateOneID(member.ID).SetSpeechVoice("removed").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		voices, err := app.GetSpeech(ctx, preferenceRequest(&v1.GetSpeechRequest{}, memberToken))
		if err != nil || voices.Msg.Selected != "\u6e29\u6696" || voices.Msg.CacheRevision == "" || agents.SpeechClient().Timeout() != 2*time.Second {
			t.Fatalf("live speech settings: %v, %v", voices, err)
		}
	})
}

func TestRuntimeSettingsNostrAdmission(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *entstore.Store) {
		ctx := t.Context()
		settings, err := runtimesettings.Open(ctx, database)
		if err != nil {
			t.Fatal(err)
		}
		app := &Server{Auth: auth.Service{DB: database, Settings: settings, Config: config.Env{SecretsConfigKey: testutil.SecretsConfigKey}}}
		admin, err := app.Auth.Register(ctx, "first@nostr-settings.test", "fixture-password")
		if err != nil {
			t.Fatal(err)
		}
		token, err := app.Auth.Issue(ctx, admin.ID)
		if err != nil {
			t.Fatal(err)
		}
		setAdmission := func(policy *v1.NostrAdmission, wantCode connect.Code) *v1.RuntimeSettings {
			t.Helper()
			_, revision := settings.AccountRevision()
			request := &v1.UpdateRuntimeSettingsRequest{
				Revision: revision,
				Group: &v1.UpdateRuntimeSettingsRequest_Account{Account: &v1.RuntimeAccountSettings{
					Registration: true, SessionTtl: "2h", NostrAdmission: policy,
				}},
			}
			response, err := app.UpdateRuntimeSettings(ctx, preferenceRequest(request, token))
			if wantCode != 0 {
				if connect.CodeOf(err) != wantCode {
					t.Fatalf("update admission: %v", err)
				}
				return nil
			}
			if err != nil {
				t.Fatal(err)
			}
			return response.Msg.Settings
		}
		phones := v1.NostrAdmission_NOSTR_ADMISSION_PHONE_VERIFIED
		setAdmission(phones.Enum(), connect.CodeInvalidArgument)
		app.Auth.Config = config.Env{NostrAuthZENPDPURL: "https://gateway.test", NostrAuthZENToken: "fixture"}
		if value := setAdmission(phones.Enum(), 0); !value.NostrAuthzenConfigured || value.Account.GetNostrAdmission() != phones {
			t.Fatalf("configured admission: %v", value)
		}
		setAdmission(v1.NostrAdmission(100).Enum(), connect.CodeInvalidArgument)
		app.Auth.Config = config.Env{}
		if value := setAdmission(nil, 0); value.NostrAuthzenConfigured || value.Account.GetNostrAdmission() != phones {
			t.Fatalf("update without admission: %v", value)
		}
		off := v1.NostrAdmission_NOSTR_ADMISSION_OFF
		if value := setAdmission(off.Enum(), 0); value.Account.GetNostrAdmission() != off || value.Account.NostrAdmission == nil {
			t.Fatalf("explicitly disabled admission: %v", value)
		}
	})
}

func TestRuntimeSettingsPatchIsAtomic(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *entstore.Store) {
		ctx := t.Context()
		settings, err := runtimesettings.Open(ctx, database)
		if err != nil {
			t.Fatal(err)
		}
		agents := agent.New(database, nil, nil, nil, 1, nil)
		agents.Settings = settings
		app := &Server{Auth: auth.Service{DB: database, Settings: settings, Config: config.Env{SecretsConfigKey: testutil.SecretsConfigKey}}, Agents: agents}
		admin, err := app.Auth.Register(ctx, "admin@settings.test", "fixture-password")
		if err != nil {
			t.Fatal(err)
		}
		token, err := app.Auth.Issue(ctx, admin.ID)
		if err != nil {
			t.Fatal(err)
		}
		before := settings.Current()
		logs := database.AuditEntry.Query().Where(auditentry.ActionEQ("settings.runtime.update"))
		patch := &v1.RuntimeSettingsPatch{
			Account: &v1.RuntimeAccountSettings{SessionTtl: "2h"},
			Agent: &v1.RuntimeAgentSettings{
				MaxConcurrentTurns: 12, QuotaConcurrentTurns: 2,
			},
			Storage: &v1.RuntimeStorageSettings{
				MaxFileBytes: 16, TrashRetention: "24h",
			},
			Speech: &v1.RuntimeSpeechSettings{
				Voices:   []*v1.RuntimeSpeechVoice{{Alias: "\u6e29\u6696", Id: "warm_voice"}},
				CfgScale: 1.25, Seed: 8, RequestTimeout: "2s", MaxAudioBytes: 1024,
			},
		}
		update := func(revision int64, value *v1.RuntimeSettingsPatch) (*connect.Response[v1.UpdateRuntimeSettingsResponse], error) {
			request := &v1.UpdateRuntimeSettingsRequest{
				Revision: revision,
				Group:    &v1.UpdateRuntimeSettingsRequest_Patch{Patch: value},
			}
			return app.UpdateRuntimeSettings(ctx, preferenceRequest(request, token))
		}
		assertStored := func(expected runtimesettings.Values, auditCount int) {
			t.Helper()
			if actual := settings.Current(); !reflect.DeepEqual(actual, expected) {
				t.Fatalf("unexpected published settings: %+v", actual)
			}
			reopened, err := runtimesettings.Open(ctx, database)
			if err != nil {
				t.Fatal(err)
			}
			if actual := reopened.Current(); !reflect.DeepEqual(actual, expected) {
				t.Fatalf("unexpected persisted settings: %+v", actual)
			}
			if actual, err := logs.Clone().Count(ctx); err != nil || actual != auditCount {
				t.Fatalf("expected %d runtime settings audit entries, got %d, %v", auditCount, actual, err)
			}
		}
		invalid := proto.CloneOf(patch)
		invalid.Speech.Voices = append(invalid.Speech.Voices, &v1.RuntimeSpeechVoice{Alias: "\u6e29\u6696", Id: "another_voice"})
		if _, err := update(before.Revision, invalid); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("invalid speech in a batch: %v", err)
		}
		if _, err := update(before.Revision, &v1.RuntimeSettingsPatch{}); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("empty batch: %v", err)
		}
		assertStored(before, 0)

		expected := runtimesettings.Values{
			Revision: before.Revision + 1,
			Account:  runtimesettings.Account{SessionTTL: 2 * time.Hour},
			Agent:    runtimesettings.Agent{MaxConcurrentTurns: 12, QuotaConcurrentTurns: 2},
			Storage:  runtimesettings.Storage{MaxFileBytes: 16, TrashRetention: 24 * time.Hour},
			Speech: runtimesettings.Speech{
				Voices: []runtimesettings.Voice{{Alias: "\u6e29\u6696", ID: "warm_voice"}}, DefaultVoice: "\u6e29\u6696",
				Instruction: before.Speech.Instruction, CFGScale: 1.25, Seed: 8, RequestTimeout: 2 * time.Second, MaxAudioBytes: 1024,
			},
		}
		response, err := update(before.Revision, patch)
		if err != nil || !proto.Equal(response.Msg.Settings, app.asRuntimeSettings(expected)) {
			t.Fatalf("unexpected batch response: %v, %v", response, err)
		}
		if got := agents.Limits(); got != expected.Agent {
			t.Fatalf("agent limits did not update: %+v", got)
		}
		if _, err := update(before.Revision, patch); connect.CodeOf(err) != connect.CodeAborted {
			t.Fatalf("stale batch: %v", err)
		}
		if _, err := update(expected.Revision, patch); err != nil {
			t.Fatalf("no-op batch: %v", err)
		}
		assertStored(expected, 1)
		entry, err := logs.Only(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var auditBefore, auditAfter runtimesettings.Values
		if err := json.Unmarshal(entry.BeforeJSON, &auditBefore); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(entry.AfterJSON, &auditAfter); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(auditBefore, before) || !reflect.DeepEqual(auditAfter, expected) {
			t.Fatalf("unexpected batch audit: before=%+v after=%+v", auditBefore, auditAfter)
		}
	})
}
