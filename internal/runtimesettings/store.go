package runtimesettings

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"clara/internal/audit"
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
	store := &Store{db: db}
	var values Values
	err := db.Write(ctx, func(tx *ent.Tx) error {
		var err error
		values, err = store.ReadInTx(ctx, tx, false)
		if !ent.IsNotFound(err) {
			return err
		}
		initial.Revision = 0
		if err := initial.normalize(); err != nil {
			return err
		}
		// Legacy speech columns are still required when creating the singleton.
		create := tx.RuntimeSetting.Create().SetID(singletonID).
			SetSpeechVoices([]byte("[]")).SetSpeechDefaultVoice("").SetSpeechInstruction("").
			SetSpeechCfgScale(0).SetSpeechSeed(0).SetSpeechRequestTimeoutNs(0).SetSpeechMaxAudioBytes(0)
		setValues(create.Mutation(), initial)
		if err := create.OnConflictColumns(runtimesetting.FieldID).Ignore().Exec(ctx); err != nil {
			return err
		}
		values, err = store.ReadInTx(ctx, tx, false)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("load runtime settings: %w", err)
	}
	store.values.Store(&values)
	return store, nil
}

func (s *Store) Current() Values {
	return *s.values.Load()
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

func (s *Store) Tools() Tools { return s.values.Load().Tools }

func (s *Store) Storage() Storage {
	return s.values.Load().Storage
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
		candidate := before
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
	return next, nil
}

// ReadInTx obtains settings from a database snapshot. Writers must lock the row.
func (s *Store) ReadInTx(ctx context.Context, tx *ent.Tx, lock bool) (Values, error) {
	query := tx.RuntimeSetting.Query().Where(runtimesetting.IDEQ(singletonID))
	if lock && s.db.Dialect() == dialect.Postgres {
		query.ForUpdate()
	}
	row, err := query.Select(
		runtimesetting.FieldRevision, runtimesetting.FieldRegistration,
		runtimesetting.FieldSearchEnabled, runtimesetting.FieldSpeechEnabled, runtimesetting.FieldDocumentEnabled,
		runtimesetting.FieldSessionTTLNs, runtimesetting.FieldNostrAdmission,
		runtimesetting.FieldMaxConcurrentTurns, runtimesetting.FieldQuotaConcurrentTurns,
		runtimesetting.FieldMaxFileBytes, runtimesetting.FieldTrashRetentionNs,
	).Only(ctx)
	if err != nil {
		return Values{}, err
	}
	return readValues(row)
}

func (v Values) Normalized() (Values, error) {
	err := v.normalize()
	return v, err
}

// RestoreInTx applies settings using the target revision read under lock.
// Call PublishCommitted after the containing transaction commits.
func (s *Store) RestoreInTx(ctx context.Context, tx *ent.Tx, before, candidate Values) (Values, error) {
	next, err := candidate.Normalized()
	if err != nil {
		return Values{}, err
	}
	next.Revision = before.Revision
	if before == next {
		return next, nil
	}
	next.Revision++
	update := tx.RuntimeSetting.UpdateOneID(singletonID)
	setValues(update.Mutation(), next)
	if err := update.Exec(ctx); err != nil {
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
		Tools:    Tools{Search: row.SearchEnabled, Speech: row.SpeechEnabled, Document: row.DocumentEnabled},
		Account: Account{
			Registration:   row.Registration,
			SessionTTL:     time.Duration(row.SessionTTLNs),
			NostrAdmission: NostrAdmission(row.NostrAdmission),
		},
		Agent: Agent{
			MaxConcurrentTurns:   row.MaxConcurrentTurns,
			QuotaConcurrentTurns: row.QuotaConcurrentTurns,
		},
		Storage: Storage{
			MaxFileBytes:   row.MaxFileBytes,
			TrashRetention: time.Duration(row.TrashRetentionNs),
		},
	}
	return values.Normalized()
}

func setValues(mutation *ent.RuntimeSettingMutation, values Values) {
	mutation.SetRevision(values.Revision)
	mutation.SetSearchEnabled(values.Tools.Search)
	mutation.SetSpeechEnabled(values.Tools.Speech)
	mutation.SetDocumentEnabled(values.Tools.Document)
	mutation.SetRegistration(values.Account.Registration)
	mutation.SetSessionTTLNs(int64(values.Account.SessionTTL))
	mutation.SetNostrAdmission(int32(values.Account.NostrAdmission))
	mutation.SetMaxConcurrentTurns(values.Agent.MaxConcurrentTurns)
	mutation.SetQuotaConcurrentTurns(values.Agent.QuotaConcurrentTurns)
	mutation.SetMaxFileBytes(values.Storage.MaxFileBytes)
	mutation.SetTrashRetentionNs(int64(values.Storage.TrashRetention))
}
