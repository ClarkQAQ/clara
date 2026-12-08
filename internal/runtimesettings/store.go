package runtimesettings

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"reflect"
	"slices"
	"sync/atomic"
	"time"

	"clara/internal/audit"
	"clara/internal/billing"
	"clara/internal/db/ent"
	"clara/internal/db/ent/runtimesetting"
	"clara/internal/db/entstore"
	"entgo.io/ent/dialect"
)

const singletonID int64 = 1

type Store struct {
	db     *entstore.Store
	values atomic.Pointer[Values]
}

func Open(ctx context.Context, db *entstore.Store) (*Store, error) {
	return OpenWithDefaults(ctx, db, Defaults())
}

// OpenWithDefaults uses initial only when the database has no runtime settings yet.
func OpenWithDefaults(ctx context.Context, db *entstore.Store, initial Values) (*Store, error) {
	var values Values
	err := db.Write(ctx, func(tx *ent.Tx) error {
		row, err := tx.RuntimeSetting.Get(ctx, singletonID)
		if ent.IsNotFound(err) {
			initial = initial.clone()
			initial.Revision = 0
			if err := initial.normalize(); err != nil {
				return err
			}
			create := tx.RuntimeSetting.Create().SetID(singletonID)
			if err := setValues(create.Mutation(), initial); err != nil {
				return err
			}
			if err := create.OnConflictColumns(runtimesetting.FieldID).Ignore().Exec(ctx); err != nil {
				return err
			}
			row, err = tx.RuntimeSetting.Get(ctx, singletonID)
		}
		if err != nil {
			return err
		}
		values, err = readValues(row)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("load runtime settings: %w", err)
	}
	store := &Store{db: db}
	store.values.Store(&values)
	return store, nil
}

func (s *Store) Current() Values {
	return s.values.Load().clone()
}

func (s *Store) Account() Account {
	return s.values.Load().Account
}

func (s *Store) AccountRevision() (Account, int64) {
	values := s.values.Load()
	return values.Account, values.Revision
}

func (s *Store) Agent() Agent {
	return s.values.Load().Agent
}

func (s *Store) Storage() Storage {
	return s.values.Load().Storage
}

func (s *Store) Speech() Speech {
	value := s.values.Load().Speech
	value.Voices = slices.Clone(value.Voices)
	return value
}

func (s *Store) Billing() billing.Settings {
	return s.values.Load().Billing.Clone()
}

func (s *Store) Update(ctx context.Context, actor audit.Actor, revision int64, change func(*Values) error) (Values, error) {
	var next Values
	err := s.db.Write(ctx, func(tx *ent.Tx) error {
		before, err := s.ReadInTx(ctx, tx, true)
		if err != nil {
			return err
		}
		if before.Revision != revision {
			return ErrConflict
		}
		candidate := before.clone()
		if err := change(&candidate); err != nil {
			return err
		}
		next, err = s.RestoreInTx(ctx, tx, before, candidate)
		if err != nil || next.Revision == before.Revision {
			return err
		}
		return audit.Record(ctx, tx, actor, "settings.runtime.update", "runtime_settings", before, next, nil)
	})
	if err != nil {
		return Values{}, err
	}
	s.PublishCommitted(next)
	return next.clone(), nil
}

// ReadInTx obtains settings from a database snapshot. Writers must lock the row.
func (s *Store) ReadInTx(ctx context.Context, tx *ent.Tx, lock bool) (Values, error) {
	query := tx.RuntimeSetting.Query().Where(runtimesetting.IDEQ(singletonID))
	if lock && s.db.Dialect() == dialect.Postgres {
		query.ForUpdate()
	}
	row, err := query.Only(ctx)
	if err != nil {
		return Values{}, err
	}
	return readValues(row)
}

func (v Values) Normalized() (Values, error) {
	next := v.clone()
	err := next.normalize()
	return next, err
}

// RestoreInTx applies settings using the target revision read under lock.
// Call PublishCommitted after the containing transaction commits.
func (s *Store) RestoreInTx(ctx context.Context, tx *ent.Tx, before, candidate Values) (Values, error) {
	next, err := candidate.Normalized()
	if err != nil {
		return Values{}, err
	}
	next.Revision = before.Revision
	if reflect.DeepEqual(before, next) {
		return next, nil
	}
	next.Revision++
	update := tx.RuntimeSetting.UpdateOneID(singletonID)
	if err := setValues(update.Mutation(), next); err != nil {
		return Values{}, err
	}
	if err := update.Exec(ctx); err != nil {
		return Values{}, err
	}
	if err := billing.ApplySettings(ctx, s.db, tx, before.Billing, next.Billing, time.Now()); err != nil {
		return Values{}, err
	}
	return next, nil
}

// PublishCommitted prevents a delayed publisher from restoring an older revision.
func (s *Store) PublishCommitted(value Values) {
	for current := s.values.Load(); current.Revision < value.Revision; current = s.values.Load() {
		if s.values.CompareAndSwap(current, &value) {
			return
		}
	}
}

func readValues(row *ent.RuntimeSetting) (Values, error) {
	values := Values{
		Revision: row.Revision,
		Account: Account{
			Registration:   row.Registration,
			SessionTTL:     time.Duration(row.SessionTTLNs),
			NostrAdmission: NostrAdmission(row.NostrAdmission),
		},
		Agent: Agent{
			MaxConcurrentTurns:   row.MaxConcurrentTurns,
			QuotaConcurrentTurns: row.QuotaConcurrentTurns,
			QuotaTokensPerMonth:  row.QuotaTokensPerMonth,
		},
		Storage: Storage{
			MaxFileBytes:      row.MaxFileBytes,
			QuotaStorageBytes: row.QuotaStorageBytes,
			TrashRetention:    time.Duration(row.TrashRetentionNs),
		},
		Speech: Speech{
			DefaultVoice:   row.SpeechDefaultVoice,
			Instruction:    row.SpeechInstruction,
			CFGScale:       row.SpeechCfgScale,
			Seed:           row.SpeechSeed,
			RequestTimeout: time.Duration(row.SpeechRequestTimeoutNs),
			MaxAudioBytes:  row.SpeechMaxAudioBytes,
		},
	}
	if err := json.Unmarshal(row.SpeechVoices, &values.Speech.Voices); err != nil {
		return Values{}, fmt.Errorf("decode speech voices: %w", err)
	}
	var err error
	values.Billing, err = billing.DecodeSettings(row.Billing)
	if err != nil {
		return Values{}, err
	}
	if err := values.normalize(); err != nil {
		return Values{}, err
	}
	return values, nil
}

func setValues(mutation *ent.RuntimeSettingMutation, values Values) error {
	voices, err := json.Marshal(values.Speech.Voices)
	if err != nil {
		return err
	}
	billingSettings, err := json.Marshal(values.Billing)
	if err != nil {
		return err
	}
	mutation.SetRevision(values.Revision)
	mutation.SetRegistration(values.Account.Registration)
	mutation.SetSessionTTLNs(int64(values.Account.SessionTTL))
	mutation.SetNostrAdmission(int32(values.Account.NostrAdmission))
	mutation.SetMaxConcurrentTurns(values.Agent.MaxConcurrentTurns)
	mutation.SetQuotaConcurrentTurns(values.Agent.QuotaConcurrentTurns)
	mutation.SetQuotaTokensPerMonth(values.Agent.QuotaTokensPerMonth)
	mutation.SetMaxFileBytes(values.Storage.MaxFileBytes)
	mutation.SetQuotaStorageBytes(values.Storage.QuotaStorageBytes)
	mutation.SetTrashRetentionNs(int64(values.Storage.TrashRetention))
	mutation.SetSpeechVoices(jsontext.Value(voices))
	mutation.SetSpeechDefaultVoice(values.Speech.DefaultVoice)
	mutation.SetSpeechInstruction(values.Speech.Instruction)
	mutation.SetSpeechCfgScale(values.Speech.CFGScale)
	mutation.SetSpeechSeed(values.Speech.Seed)
	mutation.SetSpeechRequestTimeoutNs(int64(values.Speech.RequestTimeout))
	mutation.SetSpeechMaxAudioBytes(values.Speech.MaxAudioBytes)
	mutation.SetBilling(jsontext.Value(billingSettings))
	return nil
}
