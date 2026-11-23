package runtimesettings

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/runtimesetting"
	"clara-cloud/internal/audit"
	"clara-cloud/internal/billing"
	"clara-cloud/internal/db/entstore"
	"entgo.io/ent/dialect"
)

const singletonID int64 = 1

type Store struct {
	db        *entstore.Store
	values    atomic.Pointer[Values]
	publishMu sync.Mutex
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
	// Serializing publication with the write prevents a late publisher from restoring an older revision.
	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	var next Values
	err := s.db.Write(ctx, func(tx *ent.Tx) error {
		query := tx.RuntimeSetting.Query().Where(runtimesetting.IDEQ(singletonID))
		if s.db.Dialect() == dialect.Postgres {
			query.ForUpdate()
		}
		row, err := query.Only(ctx)
		if err != nil {
			return err
		}
		if row.Revision != revision {
			return ErrConflict
		}
		before, err := readValues(row)
		if err != nil {
			return err
		}
		candidate := before.clone()
		if err := change(&candidate); err != nil {
			return err
		}
		next = candidate.clone()
		next.Revision = before.Revision
		if err := next.normalize(); err != nil {
			return err
		}
		if reflect.DeepEqual(before, next) {
			return nil
		}
		next.Revision++
		update := tx.RuntimeSetting.UpdateOneID(singletonID)
		if err := setValues(update.Mutation(), next); err != nil {
			return err
		}
		if err := update.Exec(ctx); err != nil {
			return err
		}
		if err := billing.ApplySettings(ctx, s.db, tx, before.Billing, next.Billing, time.Now()); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "settings.runtime.update", "runtime_settings", before, next, nil)
	})
	if err != nil {
		return Values{}, err
	}
	s.values.Store(&next)
	return next.clone(), nil
}

func readValues(row *ent.RuntimeSetting) (Values, error) {
	values := Values{
		Revision: row.Revision,
		Account: Account{
			Registration: row.Registration,
			SessionTTL:   time.Duration(row.SessionTTLNs),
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
