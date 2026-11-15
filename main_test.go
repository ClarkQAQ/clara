package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-cloud/internal/testutil"
)

func TestServeValidatesSecretsKeyBeforeCreatingDataDirectory(t *testing.T) {
	for _, test := range []struct {
		name, key, message string
	}{
		{"missing", "", "SECRETS_CONFIG_KEY is required"},
		{"invalid", "bad-key", "SECRETS_CONFIG_KEY must be a base64-encoded 32-byte key"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "data")
			err := serve(t.Context(), config.Env{DataRoot: root, SecretsConfigKey: test.key})
			if err == nil || !strings.Contains(err.Error(), test.message) {
				t.Fatalf("serve returned %v, want %q", err, test.message)
			}
			if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("data directory was accessed before validating the key: %v", err)
			}
		})
	}
}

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
