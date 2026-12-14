package runtimesettings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"testing"
	"time"

	"clara/internal/audit"
	"clara/internal/db/ent"
	"clara/internal/db/entstore"
)

func openDatabase(t *testing.T, cfg entstore.Config) *entstore.Store {
	t.Helper()
	db, err := entstore.Initialize(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestSettingsImportUpdateAndReopen(t *testing.T) {
	ctx := t.Context()
	cfg := entstore.Config{DataRoot: t.TempDir()}
	db := openDatabase(t, cfg)
	initial := Defaults()
	initial.Account.Registration = false
	initial.Account.SessionTTL = 21*time.Hour + 15*time.Minute
	initial.Tools = Tools{Search: true}
	settings, err := OpenWithDefaults(ctx, db, initial)
	if err != nil {
		t.Fatal(err)
	}
	before := settings.Current()
	if before != initial {
		t.Fatalf("unexpected imported settings: %+v", before)
	}

	actor := audit.Actor{Origin: "admin", Identity: "admin"}
	var callbackValue *Values
	updated, err := settings.Update(ctx, actor, before.Revision, func(values *Values) error {
		callbackValue = values
		values.Account.Registration = true
		values.Account.NostrAdmission = NostrAdmissionPhoneVerified
		values.Agent.QuotaConcurrentTurns = 0
		values.Tools = Tools{Speech: true, Document: true}
		return nil
	})
	if err != nil || updated.Revision != 1 || !updated.Account.Registration || updated.Agent.QuotaConcurrentTurns != 0 || updated.Tools != (Tools{Speech: true, Document: true}) {
		t.Fatalf("unexpected updated settings: %+v, %v", updated, err)
	}
	if settings.Account() != updated.Account || settings.Agent() != updated.Agent || settings.Storage() != updated.Storage || settings.Tools() != updated.Tools {
		t.Fatalf("group accessors returned inconsistent settings: %+v", settings.Current())
	}
	if account, revision := settings.AccountRevision(); account.NostrAdmission != NostrAdmissionPhoneVerified || revision != updated.Revision {
		t.Fatalf("incorrect admission snapshot: %+v (revision %d)", account, revision)
	}
	current := settings.Current()
	current.Tools.Search = true
	updated.Tools.Speech = false
	callbackValue.Tools.Document = false
	callbackValue.Account.Registration = false
	if snapshot := settings.Current(); snapshot.Tools != (Tools{Speech: true, Document: true}) || !snapshot.Account.Registration {
		t.Fatalf("caller modified the published settings: %+v", snapshot)
	}

	entry, err := db.AuditEntry.Query().Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if entry.ActorID != actor.Origin || entry.Action != "settings.runtime.update" {
		t.Fatalf("unexpected audit entry: %+v", entry)
	}
	var auditedBefore, auditedAfter Values
	if err := json.Unmarshal(entry.BeforeJSON, &auditedBefore); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(entry.AfterJSON, &auditedAfter); err != nil {
		t.Fatal(err)
	}
	if auditedBefore != before || auditedAfter != settings.Current() {
		t.Fatalf("unexpected audited settings: before=%+v after=%+v", auditedBefore, auditedAfter)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenWithDefaults(ctx, openDatabase(t, cfg), Values{})
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Current() != settings.Current() {
		t.Fatalf("saved settings changed after reopening: %+v", reopened.Current())
	}
}

func TestSettingsConflictAndVisibility(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db := openDatabase(t, entstore.Config{DataRoot: t.TempDir()})
	settings, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	finish := make(chan struct{})
	first := make(chan error, 1)
	go func() {
		_, err := settings.Update(ctx, audit.Actor{Identity: "admin"}, 0, func(values *Values) error {
			values.Account.Registration = false
			close(entered)
			select {
			case <-finish:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		first <- err
	}()
	select {
	case <-entered:
	case err := <-first:
		t.Fatalf("settings update exited before calling the mutator: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if current := settings.Current(); current.Revision != 0 || !current.Account.Registration {
		t.Fatalf("settings became visible before commit: %+v", current)
	}
	second := make(chan error, 1)
	go func() {
		_, err := settings.Update(ctx, audit.Actor{Identity: "admin"}, 0, func(*Values) error {
			return errors.New("stale mutator should not run")
		})
		second <- err
	}()
	close(finish)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; !errors.Is(err, ErrConflict) {
		t.Fatalf("stale revision returned %v", err)
	}
	if current := settings.Current(); current.Revision != 1 || current.Account.Registration {
		t.Fatalf("committed settings not published: %+v", current)
	}
	if count, err := db.AuditEntry.Query().Count(ctx); err != nil || count != 1 {
		t.Fatalf("expected one audited change, got %d, %v", count, err)
	}
}

func TestSettingsValidationAndRollback(t *testing.T) {
	ctx := t.Context()
	db := openDatabase(t, entstore.Config{DataRoot: t.TempDir()})
	settings, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	actor := audit.Actor{Identity: "admin"}
	for _, tc := range []struct {
		name   string
		change func(*Values)
	}{
		{"session timeout", func(v *Values) { v.Account.SessionTTL = time.Millisecond - 1 }},
		{"global concurrency", func(v *Values) { v.Agent.MaxConcurrentTurns = 0 }},
		{"trash retention", func(v *Values) { v.Storage.TrashRetention = time.Millisecond - 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := settings.Update(ctx, actor, 0, func(values *Values) error {
				tc.change(values)
				return nil
			})
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected invalid settings error, got %v", err)
			}
		})
	}
	if updated, err := settings.Update(ctx, actor, 0, func(v *Values) error {
		v.Tools = Tools{}
		return nil
	}); err != nil || updated.Revision != 0 {
		t.Fatalf("no-op should retain its revision: %+v, %v", updated, err)
	}
	if count, err := db.AuditEntry.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("failed or no-op saves created audit entries: %d, %v", count, err)
	}
	failAudit := errors.New("audit unavailable")
	db.AuditEntry.Use(func(ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(context.Context, ent.Mutation) (ent.Value, error) {
			return nil, failAudit
		})
	})
	_, err = settings.Update(ctx, actor, 0, func(values *Values) error {
		values.Account.Registration = false
		return nil
	})
	if !errors.Is(err, failAudit) {
		t.Fatalf("expected save failure when auditing failed, got %v", err)
	}
	row, err := db.RuntimeSetting.Get(ctx, singletonID)
	if err != nil || !row.Registration || row.Revision != 0 || !settings.Account().Registration {
		t.Fatalf("abort changed persisted or published settings: row=%+v, current=%+v, error=%v", row, settings.Current(), err)
	}
}

func TestSpeechNormalize(t *testing.T) {
	speech := DefaultSpeech()
	speech.Instruction = "  "
	speech.Voices = []Voice{{Alias: " 晨风 ", ID: " voice_1 "}}
	if err := speech.Normalize(); err != nil || speech.Instruction != defaultSpeechInstruction ||
		speech.DefaultVoice != "晨风" || speech.Voices[0] != (Voice{Alias: "晨风", ID: "voice_1"}) {
		t.Fatalf("normalized voice = %+v, error = %v", speech, err)
	}
	for _, tc := range []struct {
		name   string
		change func(*Speech)
	}{
		{"voice aliases", func(s *Speech) { s.Voices = []Voice{{"春", "spring"}, {" 春 ", "other"}} }},
		{"voice ID", func(s *Speech) { s.Voices = []Voice{{"春", "invalid:voice"}} }},
		{"unknown default voice", func(s *Speech) { s.DefaultVoice = "missing" }},
		{"guidance scale", func(s *Speech) { s.CFGScale = math.NaN() }},
		{"request timeout", func(s *Speech) { s.RequestTimeout = 0 }},
		{"audio size", func(s *Speech) { s.MaxAudioBytes = -1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := DefaultSpeech()
			tc.change(&s)
			if err := s.Normalize(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected invalid voice settings, got %v", err)
			}
		})
	}
}

func TestLegacySpeechColumnsAreIgnored(t *testing.T) {
	ctx := t.Context()
	db := openDatabase(t, entstore.Config{DataRoot: t.TempDir()})
	if _, err := Open(ctx, db); err != nil {
		t.Fatal(err)
	}
	const legacy = `{"legacy":true}`
	if err := db.RuntimeSetting.UpdateOneID(singletonID).SetSpeechVoices([]byte(legacy)).
		SetSpeechDefaultVoice("old").SetSpeechRequestTimeoutNs(10).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	settings, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := settings.Update(ctx, audit.Actor{Identity: "admin"}, 0, func(v *Values) error {
		v.Tools.Speech = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	row, err := db.RuntimeSetting.Get(ctx, singletonID)
	if err != nil || !row.SpeechEnabled || string(row.SpeechVoices) != legacy || row.SpeechDefaultVoice != "old" || row.SpeechRequestTimeoutNs != 10 {
		t.Fatalf("unexpected runtime settings = %+v, error = %v", row, err)
	}
}

func TestExistingSchemaGetsSettingsAndRequestBodyLimit(t *testing.T) {
	ctx := t.Context()
	cfg := entstore.Config{DataRoot: t.TempDir()}
	db := openDatabase(t, cfg)
	if err := db.RequestSetting.UpdateOneID(1).SetDays(87).SetRecordBodies(false).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	legacy, err := sql.Open("sqlite", filepath.Join(cfg.DataRoot, entstore.SQLiteFilename))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	for _, query := range []string{"DROP TABLE runtime_settings", "ALTER TABLE request_settings DROP COLUMN body_limit_bytes"} {
		if _, err := legacy.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	db = openDatabase(t, cfg)
	settings, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if settings.Current() != Defaults() {
		t.Fatalf("existing database did not get the general defaults: %+v", settings.Current())
	}
	logs, err := db.RequestSetting.Get(ctx, 1)
	if err != nil || logs.Days != 87 || logs.RecordBodies || logs.BodyLimitBytes != 2<<20 {
		t.Fatalf("unexpected request log settings after migration: %+v, %v", logs, err)
	}
}
