package testutil

import (
	"context"

	store "clara/internal/store/cloud"
)

func Open(ctx context.Context, root string) (*store.Store, error) {
	return store.Initialize(ctx, store.Config{DataRoot: root})
}

func Account(ctx context.Context, db *store.Store, id, email string) error {
	return db.Account.Create().SetID(id).SetEmail(email).SetPasswordHash("").SetCreatedAt(0).Exec(ctx)
}
