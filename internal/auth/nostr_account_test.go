package auth

import (
	"errors"
	"sync"
	"testing"
	"time"

	"clara/internal/audit"
	"clara/internal/config"
	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/entstore"
	"clara/internal/testutil"
	"fiatjaf.com/nostr"
)

func nostrTestService(t *testing.T, databaseURL string) Service {
	t.Helper()
	store, err := entstore.Initialize(t.Context(), entstore.Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return Service{DB: store, Config: config.Env{Nostr: true, Registration: true, SessionTTL: time.Hour, SecretsConfigKey: testutil.SecretsConfigKey}}
}

func TestNostrSignupAndReplay(t *testing.T) {
	testOIDCBackends(t, func(t *testing.T, databaseURL string) {
		ctx := t.Context()
		service := nostrTestService(t, databaseURL)
		pubkey := nostr.KeyOne.Public().Hex()
		expiresAt := time.Now().Add(time.Minute).UnixMilli()
		client := BrowserSessionClient(testBrowserID, "")
		var requests sync.WaitGroup
		results := make(chan error, 2)
		for range 2 {
			requests.Go(func() {
				value, signedIn, err := service.LoginNostr(ctx, pubkey, digest("one signed event"), expiresAt, "Asia/Shanghai", client)
				if err == nil {
					if !value.Admin || value.Email != "" || value.PasswordHash != "" || value.NostrPubkey != pubkey || signedIn.Token == "" {
						t.Errorf("unexpected Nostr account %+v", value)
					}
					preference, err := value.QueryAccountPreferences().Only(ctx)
					if err != nil || preference.CalendarTimezone != "Asia/Shanghai" {
						t.Errorf("Nostr signup preferences = %v, %v", preference, err)
					}
				}
				results <- err
			})
		}
		requests.Wait()
		close(results)
		var successes, replays int
		for err := range results {
			switch {
			case err == nil:
				successes++
			case errors.Is(err, ErrNostrReplay):
				replays++
			default:
				t.Fatal(err)
			}
		}
		if successes != 1 || replays != 1 {
			t.Fatalf("concurrent signup results = %d success, %d replay", successes, replays)
		}
		if count, err := service.DB.Account.Query().Where(account.EmailIsNil()).Count(ctx); err != nil || count != 1 {
			t.Fatalf("number of Nostr-only accounts = %d, %v", count, err)
		}
		service.Config.Registration = false
		value, signedIn, err := service.LoginNostr(ctx, pubkey, digest("a returning user"), expiresAt, "", client)
		if err != nil {
			t.Fatal(err)
		}
		if count, err := service.DB.Session.Query().Count(ctx); err != nil || count != 1 {
			t.Fatalf("returning Nostr client sessions = %d, %v", count, err)
		}
		profile, err := service.AuthenticateSession(ctx, "Bearer "+signedIn.Token)
		if err != nil || profile.ID != value.ID || profile.NostrPubkey != pubkey {
			t.Fatalf("Nostr session profile = %+v, %v", profile, err)
		}
		otherKey := (nostr.SecretKey{31: 2}).Public().Hex()
		otherEvent := digest("second key")
		if _, _, err := service.LoginNostr(ctx, otherKey, otherEvent, expiresAt, ""); !errors.Is(err, ErrRegistration) {
			t.Fatalf("closed registration gave %v", err)
		}
		service.Config.Registration = true
		other, _, err := service.LoginNostr(ctx, otherKey, otherEvent, expiresAt, "")
		if err != nil || other.Admin || other.ID == value.ID {
			t.Fatalf("second email-free account = %v, %v", other, err)
		}
		if err := service.DB.Account.UpdateOne(value).SetDisabled(true).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if _, _, err := service.LoginNostr(ctx, pubkey, digest("disabled account"), expiresAt, ""); !errors.Is(err, ErrCredentials) {
			t.Fatalf("disabled account signed in: %v", err)
		}
	})
}

func TestNostrLinkReauthAndUnlink(t *testing.T) {
	ctx := t.Context()
	service := nostrTestService(t, "")
	owner, bearer := newOIDCTestAccount(t, service, "owner@nostr.test")
	_, otherBearer := newOIDCTestAccount(t, service, "other@nostr.test")
	const origin = "https://clara.example.test"
	pubkey := nostr.KeyOne.Public().Hex()
	otherKey := (nostr.SecretKey{31: 2}).Public().Hex()
	expiresAt := time.Now().Add(time.Minute).UnixMilli()
	if _, err := service.BeginNostrAction(ctx, bearer, origin, NostrLink); !errors.Is(err, ErrSecurityVerification) {
		t.Fatalf("link challenge without recent verification = %v", err)
	}
	for _, authorization := range []string{bearer, otherBearer} {
		if err := service.VerifySecurityPassword(ctx, authorization, oidcFixturePassword); err != nil {
			t.Fatal(err)
		}
	}
	link, err := service.BeginNostrAction(ctx, bearer, origin, NostrLink)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.FinishNostrAction(ctx, link, "https://other.example.test", NostrLink, pubkey, digest("link"), expiresAt); !errors.Is(err, ErrNostrChallenge) {
		t.Fatalf("challenge accepted from another origin: %v", err)
	}
	if err := service.FinishNostrAction(ctx, link, origin, NostrReauth, pubkey, digest("link"), expiresAt); !errors.Is(err, ErrNostrChallenge) {
		t.Fatalf("link challenge reused as reauth: %v", err)
	}
	if err := service.FinishNostrAction(ctx, link, origin, NostrLink, pubkey, digest("link"), expiresAt); err != nil {
		t.Fatal(err)
	}
	if err := service.FinishNostrAction(ctx, link, origin, NostrLink, pubkey, digest("link retry"), expiresAt); !errors.Is(err, ErrNostrChallenge) {
		t.Fatalf("used challenge accepted a second event: %v", err)
	}
	second, err := service.BeginNostrAction(ctx, otherBearer, origin, NostrLink)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.FinishNostrAction(ctx, second, origin, NostrLink, pubkey, digest("duplicate key"), expiresAt); !errors.Is(err, ErrNostrInUse) {
		t.Fatalf("second account linked the same key: %v", err)
	}
	value, signedIn, err := service.LoginNostr(ctx, pubkey, digest("login linked key"), expiresAt, "")
	if err != nil || value.ID != owner {
		t.Fatalf("linked Nostr login account = %v, %v", value, err)
	}
	nostrBearer := "Bearer " + signedIn.Token
	reauth, err := service.BeginNostrAction(ctx, nostrBearer, origin, NostrReauth)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.FinishNostrAction(ctx, reauth, origin, NostrReauth, otherKey, digest("wrong signer"), expiresAt); !errors.Is(err, ErrCredentials) {
		t.Fatalf("wrong key verified an account: %v", err)
	}
	if err := service.FinishNostrAction(ctx, reauth, origin, NostrReauth, pubkey, digest("correct signer"), expiresAt); err != nil {
		t.Fatal(err)
	}
	if err := service.RemoveNostr(ctx, nostrBearer, "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AuthenticateSession(ctx, nostrBearer); !errors.Is(err, ErrCredentials) {
		t.Fatalf("unlinked Nostr session remained active: %v", err)
	}
	if profile, err := service.AuthenticateSession(ctx, bearer); err != nil || profile.NostrPubkey != "" {
		t.Fatalf("password session after unlink = %+v, %v", profile, err)
	}
	value, signedIn, err = service.LoginNostr(ctx, otherKey, digest("key-only account"), expiresAt, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.DB.Session.UpdateOneID(digest(signedIn.Token)).SetSecurityVerifiedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := service.RemoveNostr(ctx, "Bearer "+signedIn.Token, "", nil); !errors.Is(err, ErrLastLoginMethod) {
		t.Fatalf("removed the last sign-in method of %s: %v", value.ID, err)
	}
	if profile, err := service.AuthenticateSession(ctx, "Bearer "+signedIn.Token); err != nil || profile.NostrPubkey != otherKey {
		t.Fatalf("last Nostr sign-in method did not survive the rejected unlink: %+v, %v", profile, err)
	}
}

func TestNostrAccountBackup(t *testing.T) {
	ctx := t.Context()
	source := nostrTestService(t, "")
	target := nostrTestService(t, "")
	actor, _ := backupActor(t, target, "admin@backup.test")
	expiresAt := time.Now().Add(time.Minute).UnixMilli()
	publicKeys := []string{nostr.KeyOne.Public().Hex(), (nostr.SecretKey{31: 2}).Public().Hex()}
	owners := make(map[string]string, len(publicKeys))
	for _, pubkey := range publicKeys {
		value, _, err := source.LoginNostr(ctx, pubkey, digest(pubkey), expiresAt, "")
		if err != nil {
			t.Fatal(err)
		}
		owners[pubkey] = value.ID
	}
	var values []BackupAccount
	if err := source.DB.Read(ctx, func(tx *ent.Tx) error {
		var err error
		values, err = source.ExportBackupAccounts(ctx, tx, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(values) != 2 {
		t.Fatalf("exported %d accounts", len(values))
	}
	for _, value := range values {
		if value.Email != "" || value.ID != owners[value.NostrPubkey] {
			t.Fatalf("unexpected exported account %+v", value)
		}
	}
	if err := target.DB.Write(ctx, func(tx *ent.Tx) error {
		plan, err := target.PlanBackupAccounts(ctx, tx, nil, actor, values, false, nil, "")
		if err != nil {
			return err
		}
		if plan.Created != 2 || len(plan.Issues) != 0 {
			t.Fatalf("could not plan restoration of the two Nostr accounts: %+v", plan)
		}
		return target.ApplyBackupAccounts(ctx, tx, nil, plan, nil)
	}); err != nil {
		t.Fatal(err)
	}
	target.Config.Registration = false
	for _, pubkey := range publicKeys {
		value, _, err := target.LoginNostr(ctx, pubkey, digest(pubkey), expiresAt, "")
		if err != nil || value.ID != owners[pubkey] {
			t.Fatalf("restored Nostr login = %+v, %v", value, err)
		}
	}
	duplicate := values[0]
	duplicate.ID = "some_other_account"
	if err := target.DB.Read(ctx, func(tx *ent.Tx) error {
		plan, err := target.PlanBackupAccounts(ctx, tx, nil, audit.Actor{}, []BackupAccount{duplicate}, false, nil, "")
		if err != nil {
			return err
		}
		if plan.Skipped != 1 || len(plan.Issues) != 1 || plan.Issues[0].Reason != "account_backup_nostr_conflict" {
			t.Fatalf("Nostr public key collision was not detected: %+v", plan)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
