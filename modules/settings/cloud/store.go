package runtimesettings

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/runtimesetting"
	"clara/internal/selected/audit/cloud"
	store "clara/internal/store/cloud"
	"entgo.io/ent/dialect"
)

const singletonID int64 = 1

type Store struct {
	db     *store.Store
	values atomic.Pointer[Values]
}

func Open(ctx context.Context, db *store.Store) (*Store, error) {
	return OpenWithDefaults(ctx, db, Defaults())
}

// OpenWithDefaults seeds missing settings without replacing saved values.
func OpenWithDefaults(ctx context.Context, db *store.Store, initial Values) (*Store, error) {
	store := &Store{db: db}
	var values Values
	err := db.Write(ctx, func(tx *ent.Tx) error {
		row, err := settingsRow(ctx, tx.RuntimeSetting.Query())
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if row != nil {
			values, err = readValues(row)
			return err
		}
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
		values, err = store.ReadInTx(ctx, tx, false)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("load runtime settings: %w", err)
	}
	db.SetSQLiteBusyTimeout(values.Revision, values.Limits().SQLiteBusyTimeout)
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

// AgentInTx keeps heartbeat scheduling and settings updates in commit order.
// Acquire this lock before locking the account.
func (s *Store) AgentInTx(ctx context.Context, tx *ent.Tx) (Agent, error) {
	query := tx.RuntimeSetting.Query().Where(runtimesetting.IDEQ(singletonID))
	if s.db.Dialect() == dialect.Postgres {
		query.ForShare()
	}
	row, err := query.Select(runtimesetting.FieldMaxConcurrentTurns, runtimesetting.FieldQuotaConcurrentTurns,
		runtimesetting.FieldTickEnabled, runtimesetting.FieldTickIntervalNs).Only(ctx)
	if err != nil {
		return Agent{}, err
	}
	return readAgent(row), nil
}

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
	query := tx.RuntimeSetting.Query()
	if lock && s.db.Dialect() == dialect.Postgres {
		query.ForUpdate()
	}
	row, err := settingsRow(ctx, query)
	if err != nil {
		return Values{}, err
	}
	return readValues(row)
}

func settingsRow(ctx context.Context, query *ent.RuntimeSettingQuery) (*ent.RuntimeSetting, error) {
	return query.Where(runtimesetting.IDEQ(singletonID)).Select(
		runtimesetting.FieldRevision, runtimesetting.FieldRegistration, runtimesetting.FieldSSHEnabled, runtimesetting.FieldNostrAdmission,
		runtimesetting.FieldMaxConcurrentTurns, runtimesetting.FieldQuotaConcurrentTurns,
		runtimesetting.FieldTickEnabled, runtimesetting.FieldTickIntervalNs,
		runtimesetting.FieldMaxFileBytes, runtimesetting.FieldTrashRetentionNs, runtimesetting.FieldLimitOverrides,
	).Only(ctx)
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
	if err := setValues(update.Mutation(), next); err != nil {
		return Values{}, err
	}
	if err := update.Exec(ctx); err != nil {
		return Values{}, err
	}
	return next, nil
}

// PublishCommitted prevents a delayed publisher from restoring an older revision.
func (s *Store) PublishCommitted(value Values) {
	for current := s.values.Load(); current.Revision < value.Revision; current = s.values.Load() {
		if s.values.CompareAndSwap(current, &value) {
			s.db.SetSQLiteBusyTimeout(value.Revision, value.Limits().SQLiteBusyTimeout)
			return
		}
	}
}

func readAgent(row *ent.RuntimeSetting) Agent {
	return Agent{
		MaxConcurrentTurns:   row.MaxConcurrentTurns,
		QuotaConcurrentTurns: row.QuotaConcurrentTurns,
		TickEnabled:          row.TickEnabled,
		TickInterval:         time.Duration(row.TickIntervalNs),
	}
}

func readValues(row *ent.RuntimeSetting) (Values, error) {
	values := Values{
		Revision: row.Revision,
		Account: Account{
			Registration:   row.Registration,
			SSHEnabled:     row.SSHEnabled,
			NostrAdmission: NostrAdmission(row.NostrAdmission),
		},
		Agent: readAgent(row),
		Storage: Storage{
			MaxFileBytes:   row.MaxFileBytes,
			TrashRetention: time.Duration(row.TrashRetentionNs),
		},
	}
	if len(row.LimitOverrides) > 0 {
		if err := json.Unmarshal(row.LimitOverrides, &values.Overrides); err != nil {
			return Values{}, err
		}
	}
	return values.Normalized()
}

func setValues(mutation *ent.RuntimeSettingMutation, values Values) error {
	overrides, err := json.Marshal(values.Overrides)
	if err != nil {
		return err
	}
	mutation.SetLimitOverrides(overrides)
	mutation.SetRevision(values.Revision)
	mutation.SetRegistration(values.Account.Registration)
	mutation.SetSSHEnabled(values.Account.SSHEnabled)
	mutation.SetNostrAdmission(int32(values.Account.NostrAdmission))
	mutation.SetMaxConcurrentTurns(values.Agent.MaxConcurrentTurns)
	mutation.SetQuotaConcurrentTurns(values.Agent.QuotaConcurrentTurns)
	mutation.SetTickEnabled(values.Agent.TickEnabled)
	mutation.SetTickIntervalNs(int64(values.Agent.TickInterval))
	mutation.SetMaxFileBytes(values.Storage.MaxFileBytes)
	mutation.SetTrashRetentionNs(int64(values.Storage.TrashRetention))
	return nil
}
