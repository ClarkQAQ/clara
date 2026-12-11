package auth

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"clara/internal/config"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/auditentry"
	"clara/internal/testutil"
)

func TestRegisterFirstAdministratorAndPromoteExisting(t *testing.T) {
	ctx := context.Background()
	cfg := config.Env{DataRoot: t.TempDir(), SecretsConfigKey: testutil.SecretsConfigKey}
	database, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	service := Service{DB: database, Config: cfg}
	if _, err := service.Register(ctx, "disabled@example.test", "secure-password"); !errors.Is(err, ErrRegistration) {
		t.Fatalf("disabled registration: %v", err)
	}
	if err := service.Promote(ctx, "missing@example.test"); !errors.Is(err, ErrAccountMissing) {
		t.Fatalf("missing account: %v", err)
	}
	service.Config.Registration = true
	var workers sync.WaitGroup
	for index := range 4 {
		workers.Go(func() {
			if _, err := service.Register(ctx, fmt.Sprintf("account%d@example.test", index), "secure-password"); err != nil {
				t.Error(err)
			}
		})
	}
	workers.Wait()
	if count, err := database.Account.Query().Count(ctx); err != nil || count != 4 {
		t.Fatalf("accounts %d, err %v", count, err)
	}
	if count, err := database.Account.Query().Where(account.AdminEQ(true)).Count(ctx); err != nil || count != 1 {
		t.Fatalf("admins %d, err %v", count, err)
	}
	record, err := database.Account.Query().Where(account.AdminEQ(false)).First(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := service.Promote(ctx, record.Email); err != nil {
			t.Fatal(err)
		}
	}
	if audits, err := database.AuditEntry.Query().Where(auditentry.ActionEQ("account.promote")).Count(ctx); err != nil || audits != 1 {
		t.Fatalf("promotions %d, err %v", audits, err)
	}
}
