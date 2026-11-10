package main

import (
	"clara-cloud/internal/testutil"
	"context"
	"errors"
	"testing"

	"clara-cloud/internal/auth"
	"clara-cloud/internal/db"
)

func TestAdminCommandOnlyPromotesExistingAccount(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	t.Setenv("DATA_ROOT", root)
	ctx := context.Background()
	store, err := db.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := testutil.Account(ctx, store, "owner", "owner@example.test"); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"admin", "unknown@example.test"}); !errors.Is(err, auth.ErrAccountMissing) {
		t.Fatalf("unknown account: %v", err)
	}
	for range 2 {
		if err := run([]string{"admin", "OWNER@example.test"}); err != nil {
			t.Fatal(err)
		}
	}
	var count, admins int
	if err := store.QueryRowContext(ctx, "SELECT count(*),sum(admin) FROM accounts").Scan(&count, &admins); err != nil || count != 1 || admins != 1 {
		t.Fatalf("accounts %d, administrators %d: %v", count, admins, err)
	}
}
