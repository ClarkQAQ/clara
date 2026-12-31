// Package ledger applies capacity changes inside Cloud and billing transactions.
package ledger

import (
	"bytes"
	"context"
	"encoding/json"

	ent "clara/ent/cloud"
	"clara/ent/cloud/containerstate"
	"clara/internal/selected/containers/cloud/spec"
	store "clara/internal/store/cloud"
	"entgo.io/ent/dialect"
)

const stateID int64 = 1

func read(ctx context.Context, client *ent.Client, lock bool) (spec.State, error) {
	query := client.ContainerState.Query().Where(containerstate.IDEQ(stateID))
	if lock {
		query.ForUpdate()
	}
	row, err := query.Only(ctx)
	if err != nil {
		return spec.State{}, err
	}
	s := spec.NewState()
	if err := json.Unmarshal(row.Data, &s); err != nil {
		return spec.State{}, err
	}
	s.Normalize()
	return s, nil
}

func Snapshot(ctx context.Context, db *store.Store) (spec.State, error) {
	return read(ctx, db.Client, false)
}

// SQLite serializes IMMEDIATE writers. PostgreSQL locks the same row for
// billing, allocation and migration across all nodes.
func SnapshotInTx(ctx context.Context, db *store.Store, tx *ent.Tx, lock bool) (spec.State, error) {
	return read(ctx, tx.Client(), lock && db.Dialect() == dialect.Postgres)
}

func Edit(ctx context.Context, db *store.Store, tx *ent.Tx, change func(*spec.State) error) error {
	s, err := SnapshotInTx(ctx, db, tx, true)
	if err != nil {
		return err
	}
	before, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := change(&s); err != nil {
		return err
	}
	data, err := json.Marshal(s)
	if err != nil || bytes.Equal(data, before) {
		return err
	}
	return tx.ContainerState.UpdateOneID(stateID).SetData(data).AddRevision(1).Exec(ctx)
}
