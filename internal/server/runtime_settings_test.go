package server

import (
	"encoding/json"
	"errors"
	"io/fs"
	"reflect"
	"testing"
	"time"

	"clara/ent/cloud/auditentry"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	agent "clara/internal/selected/agent/cloud"
	audit "clara/internal/selected/audit/cloud"
	device "clara/internal/selected/devices/cloud"
	runtimesettings "clara/internal/selected/settings/cloud"
	blob "clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/billingfixture"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func TestRuntimeSettingsAuthorizeAndApply(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		settings, err := runtimesettings.Open(ctx, database)
		if err != nil {
			t.Fatal(err)
		}
		cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", SecretsConfigKey: testutil.SecretsConfigKey}
		objects, err := blob.New(ctx, database, cfg)
		if err != nil {
			t.Fatal(err)
		}
		objects.UseRuntimeSettings(settings)
		agents := agent.New(database, objects, nil, nil, 1, nil)
		agents.Settings = settings
		app := &Server{Context: Context{Auth: auth.Service{DB: database, Config: cfg, Settings: settings}, Blobs: objects, Agents: agents.Services}}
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
		beforeSave, err := app.endpoints().GetRuntimeSettings(ctx, preferenceRequest(get, adminToken))
		if err != nil {
			t.Fatal(err)
		}
		initial := beforeSave.Msg.Settings
		if value, ok := initial.DefaultLimits["upload_idle_timeout"]; !ok || value != int64(runtimesettings.UploadIdleDefault()) ||
			initial.EffectiveLimits["upload_idle_timeout"] != int64(settings.Limits().UploadIdleTimeout) {
			t.Fatal("upload defaults and effective limits must be reported separately")
		}
		change := &v1.UpdateRuntimeSettingsRequest{
			Revision: initial.Revision,
			Group:    &v1.UpdateRuntimeSettingsRequest_Account{Account: &v1.RuntimeAccountSettings{Registration: false}},
		}
		if _, err := app.endpoints().GetRuntimeSettings(ctx, connect.NewRequest(get)); connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Fatalf("anonymous read: %v", err)
		}
		if _, err := app.endpoints().GetRuntimeSettings(ctx, preferenceRequest(get, memberToken)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("member read: %v", err)
		}
		if _, err := app.endpoints().UpdateRuntimeSettings(ctx, preferenceRequest(change, memberToken)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("member write: %v", err)
		}
		accountSaved, err := app.endpoints().UpdateRuntimeSettings(ctx, preferenceRequest(change, adminToken))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.endpoints().UpdateRuntimeSettings(ctx, preferenceRequest(change, adminToken)); connect.CodeOf(err) != connect.CodeAborted {
			t.Fatalf("stale write: %v", err)
		}
		methods, err := app.endpoints().GetAuthMethods(ctx, connect.NewRequest(&v1.GetAuthMethodsRequest{}))
		if err != nil || methods.Msg.Registration {
			t.Fatalf("password registration abilities: %v, %v", methods, err)
		}
		if _, err := app.Auth.Register(ctx, "closed@settings.test", "fixture-password"); !errors.Is(err, auth.ErrRegistration) {
			t.Fatalf("registration after closing: %v", err)
		}
		newToken, err := app.Auth.Issue(ctx, member.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.Auth.PruneCredentials(ctx, time.Now().AddDate(10, 0, 0)); err != nil {
			t.Fatal(err)
		}
		for _, token := range []string{memberToken, newToken} {
			sessions, err := app.endpoints().ListSessions(ctx, preferenceRequest(&v1.ListSessionsRequest{}, token))
			if err != nil || len(sessions.Msg.Sessions) != 2 {
				t.Fatalf("sessions after credential cleanup = %v, error = %v", sessions, err)
			}
		}
		storageChange := &v1.UpdateRuntimeSettingsRequest{
			Revision: accountSaved.Msg.Settings.Revision,
			Group: &v1.UpdateRuntimeSettingsRequest_Storage{Storage: &v1.RuntimeStorageSettings{
				MaxFileBytes: 4, TrashRetention: "1h",
			}},
		}
		_, err = app.endpoints().UpdateRuntimeSettings(ctx, preferenceRequest(storageChange, adminToken))
		if err != nil {
			t.Fatal(err)
		}
		if usage, err := app.endpoints().GetUsage(ctx, preferenceRequest(&v1.GetUsageRequest{}, memberToken)); err != nil || !usage.Msg.StorageDisabled {
			t.Fatalf("storage without a plan: %v, %v", usage, err)
		}
		if _, err := app.endpoints().BillingService().SaveCatalog(ctx, audit.Actor{Identity: admin.ID}, 0, billingfixture.Settings(6)); err != nil {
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
		usage, err := app.endpoints().GetUsage(ctx, preferenceRequest(&v1.GetUsageRequest{}, memberToken))
		if err != nil || usage.Msg.StorageDisabled || usage.Msg.StorageQuota != 6 || usage.Msg.StorageBytes != 4 {
			t.Fatalf("usage = %v, error = %v", usage, err)
		}
	})
}

func TestRuntimeSettingsSSH(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		settings, err := runtimesettings.Open(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		app := &Server{Context: Context{Auth: auth.Service{DB: db, Settings: settings, Config: config.Env{SecretsConfigKey: testutil.SecretsConfigKey}}, Devices: &device.Service{DB: db}}}
		admin, err := app.Auth.Register(ctx, "admin@ssh-settings.test", "fixture-password")
		if err != nil {
			t.Fatal(err)
		}
		token, err := app.Auth.Issue(ctx, admin.ID)
		if err != nil {
			t.Fatal(err)
		}
		start, err := app.endpoints().GetRuntimeSettings(ctx, preferenceRequest(&v1.GetRuntimeSettingsRequest{}, token))
		if err != nil || start.Msg.Settings.Account.SshEnabled == nil || start.Msg.Settings.Account.GetSshEnabled() || app.Devices.SSHEnabled() {
			t.Fatalf("unexpected initial SSH settings: %v, %v", start, err)
		}
		update := func(enabled *bool, want bool) {
			t.Helper()
			request := &v1.UpdateRuntimeSettingsRequest{
				Revision: settings.Current().Revision,
				Group: &v1.UpdateRuntimeSettingsRequest_Patch{Patch: &v1.RuntimeSettingsPatch{
					Account: &v1.RuntimeAccountSettings{Registration: true, SshEnabled: enabled},
				}},
			}
			result, err := app.endpoints().UpdateRuntimeSettings(ctx, preferenceRequest(request, token))
			if err != nil || result.Msg.Settings.Account.GetSshEnabled() != want || settings.Account().SSHEnabled != want || app.Devices.SSHEnabled() != want {
				t.Fatalf("SSH enabled, want %t: %v, %v", want, result, err)
			}
		}
		update(new(true), true)
		update(nil, true)
		update(new(false), false)
	})
}

func TestRuntimeSettingsNostrAdmission(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		settings, err := runtimesettings.Open(ctx, database)
		if err != nil {
			t.Fatal(err)
		}
		app := &Server{Context: Context{Auth: auth.Service{DB: database, Settings: settings, Config: config.Env{SecretsConfigKey: testutil.SecretsConfigKey}}}}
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
					Registration: true, NostrAdmission: policy,
				}},
			}
			response, err := app.endpoints().UpdateRuntimeSettings(ctx, preferenceRequest(request, token))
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
	forEachServerDatabase(t, func(t *testing.T, database *store.Store) {
		ctx := t.Context()
		settings, err := runtimesettings.Open(ctx, database)
		if err != nil {
			t.Fatal(err)
		}
		agents := agent.New(database, nil, nil, nil, 1, nil)
		agents.Settings = settings
		app := &Server{Context: Context{Auth: auth.Service{DB: database, Settings: settings, Config: config.Env{SecretsConfigKey: testutil.SecretsConfigKey}}, Agents: agents.Services}}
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
			LimitOverrides: map[string]int64{"pdf_bytes": 64, "image_bytes": 8},
			Account:        &v1.RuntimeAccountSettings{Registration: false},
			Agent: &v1.RuntimeAgentSettings{
				MaxConcurrentTurns: 12, QuotaConcurrentTurns: 2,
				TickEnabled: new(false), TickInterval: new("45m"),
			},
			Storage: &v1.RuntimeStorageSettings{
				MaxFileBytes: 16, TrashRetention: "24h",
			},
		}
		update := func(revision int64, value *v1.RuntimeSettingsPatch) (*connect.Response[v1.UpdateRuntimeSettingsResponse], error) {
			request := &v1.UpdateRuntimeSettingsRequest{
				Revision: revision,
				Group:    &v1.UpdateRuntimeSettingsRequest_Patch{Patch: value},
			}
			return app.endpoints().UpdateRuntimeSettings(ctx, preferenceRequest(request, token))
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
		invalid.Storage.MaxFileBytes = 0
		if _, err := update(before.Revision, invalid); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("invalid file limit in a batch: %v", err)
		}
		for _, interval := range []string{"", "10", "0s", "-1m", "500us"} {
			invalid := proto.CloneOf(patch)
			invalid.Agent.TickInterval = &interval
			if _, err := update(before.Revision, invalid); connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("invalid Tick interval %q in a batch: %v", interval, err)
			}
		}
		if _, err := update(before.Revision, &v1.RuntimeSettingsPatch{}); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("empty batch: %v", err)
		}
		assertStored(before, 0)

		expected := runtimesettings.Values{
			Overrides: runtimesettings.Limits{PDFBytes: 64, ImageBytes: 8},
			Revision:  before.Revision + 1,
			Account:   runtimesettings.Account{Registration: false},
			Agent:     runtimesettings.Agent{MaxConcurrentTurns: 12, QuotaConcurrentTurns: 2, TickEnabled: false, TickInterval: 45 * time.Minute},
			Storage:   runtimesettings.Storage{MaxFileBytes: 16, TrashRetention: 24 * time.Hour},
		}
		response, err := update(before.Revision, patch)
		if err != nil || !proto.Equal(response.Msg.Settings, app.endpoints().AsRuntimeSettings(expected)) {
			t.Fatalf("unexpected batch response: %v, %v", response, err)
		}
		if agent := response.Msg.Settings.Agent; agent.TickEnabled == nil || agent.GetTickEnabled() || agent.GetTickInterval() != expected.Agent.TickInterval.String() {
			t.Fatalf("unexpected Tick settings: %v", agent)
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
		legacy := proto.CloneOf(patch)
		legacy.LimitOverrides = nil
		legacy.Agent.TickEnabled, legacy.Agent.TickInterval = nil, nil
		if _, err := update(expected.Revision, legacy); err != nil {
			t.Fatalf("batch without Tick fields: %v", err)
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
		if _, err := update(expected.Revision, &v1.RuntimeSettingsPatch{LimitOverrides: map[string]int64{"image_bytes": 0, "pdf_bytes": -1}}); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("invalid override: %v", err)
		}
		assertStored(expected, 1)
		if _, err := update(expected.Revision, &v1.RuntimeSettingsPatch{LimitOverrides: map[string]int64{"image_bytes": 0}}); err != nil {
			t.Fatal(err)
		}
		expected.Revision++
		expected.Overrides.ImageBytes = 0
		assertStored(expected, 2)
		bootstrap, err := app.endpoints().GetClientLimits(ctx, connect.NewRequest(&v1.GetClientLimitsRequest{WebTimeoutsOnly: true}))
		if err != nil || !reflect.DeepEqual(bootstrap.Msg.Limits, expected.Limits().WebTimeouts()) || bootstrap.Msg.LiveDictation {
			t.Fatalf("public timeouts: %v, %v", bootstrap, err)
		}
		client, err := app.endpoints().GetClientLimits(ctx, preferenceRequest(&v1.GetClientLimitsRequest{}, token))
		if err != nil || client.Msg.Limits["image_bytes"] != 16 || client.Msg.Limits["pdf_bytes"] != 64 {
			t.Fatalf("client limits = %v, %v", client, err)
		}
	})
}
