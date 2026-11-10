package auth

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
)

func TestRegisterFirstAdministratorAndPromoteExisting(t *testing.T) {
	ctx := context.Background()
	cfg := config.Env{DataRoot: t.TempDir()}
	database, err := db.Open(ctx, cfg.DataRoot)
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
	var admins, count int
	if err := database.QueryRowContext(ctx, "SELECT sum(admin),count(*) FROM accounts").Scan(&admins, &count); err != nil || admins != 1 || count != 4 {
		t.Fatalf("admins %d, accounts %d, err %v", admins, count, err)
	}
	var email string
	if err := database.QueryRowContext(ctx, "SELECT email FROM accounts WHERE admin=0 LIMIT 1").Scan(&email); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := service.Promote(ctx, email); err != nil {
			t.Fatal(err)
		}
	}
	var audits int
	if err := database.For(db.Audit).QueryRowContext(ctx, "SELECT count(*) FROM audit_entries WHERE action='account.promote'").Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("promotions %d, err %v", audits, err)
	}
}
