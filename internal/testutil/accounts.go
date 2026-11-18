package testutil

import (
	"context"

	"clara-cloud/internal/db/entstore"
)

func Open(ctx context.Context, root string) (*entstore.Store, error) {
	return entstore.Initialize(ctx, entstore.Config{DataRoot: root})
}

func Account(ctx context.Context, store *entstore.Store, id, email string) error {
	return store.Account.Create().SetID(id).SetEmail(email).SetPasswordHash("").SetCreatedAt(0).Exec(ctx)
}
