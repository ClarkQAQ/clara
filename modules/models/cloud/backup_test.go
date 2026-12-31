package relay

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/config"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/audit/cloud"
	store "clara/internal/store/cloud"
)

func backupRelay(t *testing.T, key byte, currency string) *Service {
	t.Helper()
	return backupRelayDB(t, key, currency, "")
}

func backupRelayDB(t *testing.T, key byte, currency, dsn string) *Service {
	t.Helper()
	db, err := store.Initialize(t.Context(), store.Config{DataRoot: t.TempDir(), DatabaseURL: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cfg := config.Env{BillingCurrency: currency}
	if key != 0 {
		cfg.SecretsConfigKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{key}, 32))
	}
	service, err := New(db, auth.Service{DB: db}, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)
	return service
}

func exportRouting(t *testing.T, service *Service, channels, models bool) ([]BackupChannel, []BackupModel) {
	t.Helper()
	ctx := t.Context()
	var c []BackupChannel
	var m []BackupModel
	if err := service.DB.Read(ctx, func(tx *ent.Tx) error {
		var err error
		c, m, err = service.ExportBackupRouting(ctx, tx, channels, models)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return c, m
}

func planRouting(t *testing.T, service *Service, channels []BackupChannel, models []BackupModel, overwrite bool, currency string) RoutingBackupPlan {
	t.Helper()
	ctx := t.Context()
	var plan RoutingBackupPlan
	if err := service.DB.Read(ctx, func(tx *ent.Tx) error {
		var err error
		plan, err = service.PlanBackupRouting(ctx, tx, channels, models, overwrite, currency)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return plan
}

func applyRouting(t *testing.T, service *Service, channels []BackupChannel, models []BackupModel, overwrite bool, currency string) error {
	t.Helper()
	ctx := t.Context()
	return service.WriteBackup(ctx, func(tx *ent.Tx) error {
		plan, err := service.PlanBackupRouting(ctx, tx, channels, models, overwrite, currency)
		if err != nil {
			return err
		}
		return service.ApplyBackupRouting(ctx, tx, plan)
	})
}

func TestBackupRoutingRoundTripAcrossDeploymentKeys(t *testing.T) {
	ctx := t.Context()
	source := backupRelay(t, 1, "USD")
	target := backupRelay(t, 2, "USD")
	channel, err := source.PutChannel(ctx, audit.Actor{}, Channel{
		Name: "source", Endpoint: "https://upstream.test", Enabled: true, Protocols: []string{"responses", "completions"},
		ModelProtocols: map[string]string{"first": "completions", "second": "responses"},
		Models:         []string{"first", "second"}, Keys: []Key{{ID: "key", Name: "Primary", Enabled: true, Secret: new("source-secret")}},
		Headers: []Header{{Name: "X-Tenant", Value: new("source-tenant")}}, Parameters: new(`{"temperature":0.25}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	sourceModel, err := source.PutModel(ctx, audit.Actor{}, Model{
		ID: "alias", DisplayName: "Alias", APIEnabled: true, InternalEnabled: true, ContextWindow: 32000, MaxOutput: 4096,
		Modalities: []string{"text", "audio"}, ReasoningLevels: []ReasoningLevel{{Level: "high", DisplayName: "High"}},
		Candidates: []Candidate{{ChannelID: channel.ID, Model: "first"}, {ChannelID: channel.ID, Model: "second"}}, Active: 1,
		ActiveKeyID: "key", Price: &Price{Name: "Standard", Input: "1", CacheRead: "0.1", Output: "2",
			WeeklySchedule: &WeeklyPriceSchedule{Timezone: "UTC", Rules: []WeeklyPriceRule{
				{Weekdays: []int32{1}, AllDay: true, Input: "2", Output: "3"},
			}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sourceModel, err = source.PutModel(ctx, audit.Actor{}, sourceModel)
	if err != nil {
		t.Fatal(err)
	}
	channels, models := exportRouting(t, source, true, true)
	if len(channels) != 1 || len(models) != 1 || models[0].Active != 1 || models[0].ActiveKeyID != "key" {
		t.Fatalf("exported invalid routing identities: %d channels, %+v models", len(channels), models)
	}
	raw, err := json.Marshal(channels)
	if err != nil || !bytes.Contains(raw, []byte(`"model_protocols"`)) {
		t.Fatalf("missing model protocols in channel backup: %v", err)
	}
	channels = nil
	if err := json.Unmarshal(raw, &channels); err != nil {
		t.Fatal(err)
	}
	if existing, _, err := target.Models(ctx, "reader"); err != nil || len(existing) != 0 {
		t.Fatalf("target catalog: %+v, %v", existing, err)
	}
	preview := planRouting(t, target, channels, models, false, "USD")
	if preview.ChannelCreated != 1 || preview.ModelCreated != 1 || len(preview.Issues) != 0 || preview.Fingerprint == "" {
		t.Fatalf("invalid import plan: %+v", preview.Issues)
	}
	if err := applyRouting(t, target, channels, models, false, "USD"); err != nil {
		t.Fatal(err)
	}
	imported, _, err := target.Models(ctx, "reader")
	if err != nil || len(imported) != 1 {
		t.Fatalf("catalog cache after import: %+v, %v", imported, err)
	}
	value := imported[0]
	if value.Active != 1 || value.ActiveKeyID != "key" || value.Revision != 1 || value.Revision == sourceModel.Revision ||
		value.PriceVersion == 0 || !equalJSON(value.Price, sourceModel.Price) || value.Price.Currency != "USD" {
		t.Fatalf("invalid restored model: %+v, price: %+v", value, value.Price)
	}
	version, err := target.DB.ModelPrice.Get(ctx, value.PriceVersion)
	if err != nil || version.ModelID != value.ID {
		t.Fatalf("restored model price history: %+v, %v", version, err)
	}
	restoredChannel, creds, err := target.channel(ctx, target.DB.Client, channel.ID)
	if err != nil || creds.Keys["key"] != "source-secret" || creds.Headers["X-Tenant"] != "source-tenant" ||
		string(creds.Parameters["temperature"]) != "0.25" {
		t.Fatal("restored channel values could not be decrypted with the target key")
	}
	if !maps.Equal(restoredChannel.ModelProtocols, channel.ModelProtocols) {
		t.Fatalf("restored model protocols: %v", restoredChannel.ModelProtocols)
	}
	original, err := source.DB.ModelChannel.Get(ctx, channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := target.DB.ModelChannel.Get(ctx, channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(original.Credentials, restored.Credentials) {
		t.Fatal("destination reused source ciphertext")
	}
	skipped := planRouting(t, target, channels, models, false, "USD")
	if skipped.ChannelSkipped != 1 || skipped.ModelSkipped != 1 || skipped.Fingerprint == preview.Fingerprint {
		t.Fatalf("skip plan or fingerprint did not reflect destination state")
	}
	skipped = planRouting(t, target, channels, models, true, "USD")
	if skipped.ChannelSkipped != 1 || skipped.ModelSkipped != 1 {
		t.Fatal("overwrite should skip identical routing")
	}
	channels[0].ModelProtocols = map[string]string{"first": "invalid"}
	if invalid := planRouting(t, target, channels, nil, true, "USD"); len(invalid.Issues) != 1 || invalid.Issues[0].Reason != "model_route_invalid" {
		t.Fatalf("invalid backup model protocol: %+v", invalid.Issues)
	}
	channels[0].ModelProtocols = nil
	if err := applyRouting(t, target, channels, nil, true, "USD"); err != nil {
		t.Fatal(err)
	}
	if legacy, err := channelConfig(ctx, target.DB.Client, channel.ID); err != nil || len(legacy.ModelProtocols) != 0 {
		t.Fatalf("legacy channel restore: %v, %v", legacy.ModelProtocols, err)
	}
}

func TestBackupRoutingValidatesFinalDependencies(t *testing.T) {
	ctx := t.Context()
	service, channel := catalogCacheFixture(t)
	value, err := service.PutModel(ctx, audit.Actor{}, Model{
		ID: "alias", InternalEnabled: true, Candidates: []Candidate{{ChannelID: channel.ID, Model: "primary"}},
		Price: &Price{Name: "Original", Input: "1", Output: "2", WeeklySchedule: &WeeklyPriceSchedule{
			Timezone: "UTC", Rules: []WeeklyPriceRule{{Weekdays: []int32{1}, AllDay: true, Input: "2", Output: "3"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	channels, models := exportRouting(t, service, true, true)
	channels[0].Models = []string{"secondary"}
	models[0].Candidates[0].Model = "secondary"
	models[0].Price = &Price{Input: "8", Output: "9"}
	plan := planRouting(t, service, channels, nil, true, "")
	if len(plan.Issues) != 1 || plan.Issues[0].Reason != "backup_model_channel_in_use" ||
		plan.Issues[0].Params["model_id"] != value.ID {
		t.Fatalf("channel-only overwrite should block: %+v", plan.Issues)
	}
	if err := applyRouting(t, service, channels, nil, true, ""); !errors.Is(err, ErrRoute) {
		t.Fatalf("blocked apply: %v", err)
	}
	plan = planRouting(t, service, nil, []BackupModel{{
		ID: "missing", InternalEnabled: true, Candidates: []Candidate{{ChannelID: "unavailable", Model: "secondary"}},
	}}, false, "")
	if len(plan.Issues) != 1 || plan.Issues[0].Reason != "backup_model_channel_missing" {
		t.Fatalf("model-only overwrite with missing channel should block: %+v", plan.Issues)
	}
	if err := applyRouting(t, service, channels, models, true, ""); err != nil {
		t.Fatal(err)
	}
	got, err := service.cachedModel(ctx, value.ID)
	if err != nil || got.Candidates[0].Model != "secondary" || got.Price == nil || got.Price.Name != "" || got.Price.WeeklySchedule != nil ||
		got.PriceVersion == value.PriceVersion || got.Revision != value.Revision+1 {
		t.Fatalf("joint overwrite did not apply exact source values: %+v, %v", got, err)
	}
}

func TestBackupRoutingReportsCredentialsAndPriceIssues(t *testing.T) {
	service := backupRelay(t, 0, "EUR")
	plan := planRouting(t, service, []BackupChannel{{
		ID: "protected", Name: "protected", Endpoint: "https://upstream.test", Protocols: []string{"responses"}, Models: []string{"upstream"},
		Parameters: json.RawMessage(`{"temperature":0.1}`),
	}}, []BackupModel{{ID: "priced", Price: &Price{Input: "2", Output: "3"}}}, false, "USD")
	for _, reason := range []string{"backup_channel_encryption_unavailable", "billing_currency_mismatch"} {
		if !slices.ContainsFunc(plan.Issues, func(issue BackupRoutingIssue) bool { return issue.Blocking && issue.Reason == reason }) {
			t.Fatalf("missing %q: %+v", reason, plan.Issues)
		}
	}
}

func TestBackupRoutingPreservesManualActiveKey(t *testing.T) {
	ctx := t.Context()
	source := backupRelay(t, 1, "")
	target := backupRelay(t, 2, "")
	backupChannel := Channel{
		ID: "channel", Name: "channel", Endpoint: "https://upstream.test", Enabled: true, Protocols: []string{"responses"},
		Models: []string{"upstream"}, Keys: []Key{{ID: "fallback", Name: "Fallback", Enabled: true, Secret: new("fallback-secret")}},
	}
	if _, err := target.PutChannel(ctx, audit.Actor{}, backupChannel); err != nil {
		t.Fatal(err)
	}
	// PutChannel clears secret pointers in the slice supplied by the caller.
	backupChannel.Keys = []Key{
		{ID: "fallback", Name: "Fallback", Enabled: true, Secret: new("fallback-secret")},
		{ID: "manual", Name: "Manual", Enabled: true, Secret: new("manual-secret")},
	}
	channel, err := source.PutChannel(ctx, audit.Actor{}, backupChannel)
	if err != nil {
		t.Fatal(err)
	}
	model, err := source.PutModel(ctx, audit.Actor{}, Model{
		ID: "manual-model", InternalEnabled: true, ActiveKeyID: "manual",
		Candidates: []Candidate{{ChannelID: channel.ID, Model: "upstream"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, models := exportRouting(t, source, false, true)
	if len(models) != 1 || models[0].ActiveKeyID != "manual" {
		t.Fatalf("model-only export lost an active key: %+v", models)
	}
	plan := planRouting(t, target, nil, models, false, "")
	if len(plan.Issues) != 1 || plan.Issues[0].Reason != "backup_model_key_missing" || plan.Issues[0].Params["key_id"] != "manual" {
		t.Fatalf("missing manual key was not reported: %+v", plan.Issues)
	}
	channels, _ := exportRouting(t, target, true, false)
	plan = planRouting(t, source, channels, nil, true, "")
	if len(plan.Issues) != 1 || plan.Issues[0].Reason != "backup_model_channel_in_use" || plan.Issues[0].Params["key_id"] != "manual" {
		t.Fatalf("channel-only overwrite would remove a manual key: %+v", plan.Issues)
	}

	channel.Keys = channel.Keys[:1]
	if _, err := source.PutChannel(ctx, audit.Actor{}, channel); err != nil {
		t.Fatal(err)
	}
	targets, err := source.targets(ctx, model)
	if err != nil || len(targets) != 1 || targets[0].KeyID != "fallback" {
		t.Fatalf("legacy model did not route to fallback: %+v, %v", targets, err)
	}
	channels[0].Name = "Renamed"
	plan = planRouting(t, source, channels, nil, true, "")
	if plan.ChannelUpdated != 1 || len(plan.Issues) != 0 {
		t.Fatalf("an already missing manual key blocked a channel update: %+v", plan.Issues)
	}
	_, models = exportRouting(t, source, false, true)
	if len(models) != 1 || models[0].ActiveKeyID != "" {
		t.Fatalf("export included a stale manual key: %+v", models)
	}
	if err := applyRouting(t, target, nil, models, false, ""); err != nil {
		t.Fatalf("import of normalized backup: %v", err)
	}
	restored, err := target.cachedModel(ctx, model.ID)
	if err != nil {
		t.Fatal(err)
	}
	targets, err = target.targets(ctx, restored)
	if err != nil || len(targets) != 1 || targets[0].KeyID != "fallback" {
		t.Fatalf("restored model did not route to fallback: %+v, %v", targets, err)
	}
}
