package cloud

import (
	"errors"
	"testing"

	ent "clara/ent/cloud"
)

func TestAccountTimezone(t *testing.T) {
	ctx := t.Context()
	db, err := Initialize(ctx, Config{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Account.Create().SetID("owner").SetEmail("owner@example.test").SetPasswordHash("demo").SetCreatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	check := func(preferences *ent.AccountPreferenceClient, want string) {
		t.Helper()
		zone, err := AccountTimezone(ctx, preferences, "owner")
		if err != nil || zone.String() != want {
			t.Fatalf("account time zone = %v, %v, want %q", zone, err, want)
		}
	}
	check(db.AccountPreference, "Asia/Shanghai")
	if err := db.AccountPreference.Create().SetAccountID("owner").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	check(db.AccountPreference, "Asia/Shanghai")
	rollback := errors.New("rollback")
	if err := db.Write(ctx, func(tx *ent.Tx) error {
		if err := tx.AccountPreference.Update().SetCalendarTimezone("Asia/Kathmandu").Exec(ctx); err != nil {
			return err
		}
		check(tx.AccountPreference, "Asia/Kathmandu")
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	check(db.AccountPreference, "Asia/Shanghai")
}
