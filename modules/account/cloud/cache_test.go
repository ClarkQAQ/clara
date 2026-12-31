package auth

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/session"
	"clara/internal/config"
	"clara/internal/selected/audit/cloud"
	"clara/internal/testutil"
)

const cachedAccountID = "account_cached"

func cachedAuthFixture(t *testing.T) Service {
	t.Helper()
	store, err := testutil.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	err = store.Account.Create().SetID(cachedAccountID).SetEmail("cache@example.test").SetPasswordHash("").SetCreatedAt(0).Exec(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return Service{DB: store, Config: config.Env{SecretsConfigKey: testutil.SecretsConfigKey}}
}

func issueCachedBearer(t *testing.T, service Service) (string, string) {
	t.Helper()
	token, err := service.Issue(t.Context(), cachedAccountID)
	if err != nil {
		t.Fatal(err)
	}
	return "Bearer " + token, digest(token)
}

func rotateCachedKey(t *testing.T, service Service) string {
	t.Helper()
	key, _, err := service.RotateKey(t.Context(), audit.Actor{Identity: cachedAccountID})
	if err != nil {
		t.Fatal(err)
	}
	return "Bearer " + key
}

func countCacheQueries(counter *atomic.Int32) ent.Interceptor {
	return ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			counter.Add(1)
			return next.Query(ctx, query)
		})
	})
}

func TestCredentialCachesReuseAndInvalidate(t *testing.T) {
	ctx := t.Context()
	service := cachedAuthFixture(t)
	current, _ := issueCachedBearer(t, service)
	other, otherDigest := issueCachedBearer(t, service)
	key := rotateCachedKey(t, service)
	var accounts, sessions, keys atomic.Int32
	service.DB.Account.Intercept(countCacheQueries(&accounts))
	service.DB.Session.Intercept(countCacheQueries(&sessions))
	service.DB.APIKey.Intercept(countCacheQueries(&keys))

	for range 2 {
		for _, header := range []string{current, other} {
			if profile, err := service.AuthenticateSession(ctx, header); err != nil || profile.Label() != "cache@example.test" {
				t.Fatalf("authenticate session: %+v, %v", profile, err)
			}
		}
		if id, err := service.AuthenticateKey(ctx, key); err != nil || id != cachedAccountID {
			t.Fatalf("authenticate API key: %s, %v", id, err)
		}
		if actor, err := service.Actor(ctx, current, cachedAccountID); err != nil || actor.Identity != cachedAccountID {
			t.Fatalf("authenticate audit actor: %+v, %v", actor, err)
		}
	}
	if accounts.Load() != 1 || sessions.Load() != 2 || keys.Load() != 1 {
		t.Fatalf("warmed caches queried accounts %d, sessions %d, API keys %d", accounts.Load(), sessions.Load(), keys.Load())
	}

	if err := service.DB.Account.UpdateOneID(cachedAccountID).SetSpeechVoice("new-voice").SetDisplayName("New name").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if profile, err := service.AuthenticateSession(ctx, current); err != nil || profile.SpeechVoice != "new-voice" || profile.Label() != "New name" {
		t.Fatalf("profile after update: %+v, %v", profile, err)
	}
	if err := service.RevokeSession(ctx, audit.Actor{Identity: cachedAccountID}, otherDigest); err != nil {
		t.Fatal(err)
	}
	queriesAfterRevoke := sessions.Load()
	if _, err := service.AuthenticateSession(ctx, other); !errors.Is(err, ErrCredentials) {
		t.Fatalf("revoked session: %v", err)
	}
	if _, err := service.AuthenticateSession(ctx, current); err != nil || sessions.Load() != queriesAfterRevoke+1 {
		t.Fatalf("single revoke evicted another session: %d queries, %v", sessions.Load(), err)
	}

	newKey := rotateCachedKey(t, service)
	if _, err := service.AuthenticateKey(ctx, key); !errors.Is(err, ErrCredentials) {
		t.Fatalf("old API key after rotation: %v", err)
	}
	if id, err := service.AuthenticateKey(ctx, newKey); err != nil || id != cachedAccountID {
		t.Fatalf("new API key: %s, %v", id, err)
	}
	if err := service.Revoke(ctx, current); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Actor(ctx, current, cachedAccountID); !errors.Is(err, ErrCredentials) {
		t.Fatalf("actor after logout: %v", err)
	}
}

func TestCredentialCachesFollowAccountCommit(t *testing.T) {
	ctx := t.Context()
	service := cachedAuthFixture(t)
	header, _ := issueCachedBearer(t, service)
	key := rotateCachedKey(t, service)
	if _, err := service.AuthenticateSession(ctx, header); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AuthenticateKey(ctx, key); err != nil {
		t.Fatal(err)
	}
	var accounts, sessions, keys atomic.Int32
	service.DB.Account.Intercept(countCacheQueries(&accounts))
	service.DB.Session.Intercept(countCacheQueries(&sessions))
	service.DB.APIKey.Intercept(countCacheQueries(&keys))

	rollback := errors.New("rollback account changes")
	if err := service.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := tx.Account.UpdateOneID(cachedAccountID).SetDisabled(true).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.Session.Delete().Where(session.AccountIDEQ(cachedAccountID)).Exec(ctx); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if _, err := service.AuthenticateSession(ctx, header); err != nil {
		t.Fatalf("session after rolling back disable: %v", err)
	}
	if _, err := service.AuthenticateKey(ctx, key); err != nil {
		t.Fatalf("API key after rolling back disable: %v", err)
	}
	if accounts.Load() != 0 || sessions.Load() != 0 || keys.Load() != 0 {
		t.Fatalf("rollback invalidated caches: accounts %d, sessions %d, API keys %d", accounts.Load(), sessions.Load(), keys.Load())
	}

	if err := service.DB.Write(ctx, func(tx *ent.Tx) error {
		return tx.Account.UpdateOneID(cachedAccountID).SetDisabled(true).Exec(ctx)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AuthenticateSession(ctx, header); !errors.Is(err, ErrCredentials) {
		t.Fatalf("session after disabling account: %v", err)
	}
	if _, err := service.AuthenticateKey(ctx, key); !errors.Is(err, ErrCredentials) {
		t.Fatalf("API key after disabling account: %v", err)
	}
}

func TestCredentialPruningPreservesSessions(t *testing.T) {
	ctx := t.Context()
	service := cachedAuthFixture(t)
	header, id := issueCachedBearer(t, service)
	if err := service.DB.Session.UpdateOneID(id).SetSignedInAt(time.Now().AddDate(-10, 0, 0).UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	_, newerID := issueCachedBearer(t, service)
	if _, err := service.AuthenticateSession(ctx, header); err != nil {
		t.Fatal(err)
	}
	var queries atomic.Int32
	service.DB.Session.Intercept(countCacheQueries(&queries))
	if err := service.PruneCredentials(ctx, time.Now().AddDate(10, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AuthenticateSession(ctx, header); err != nil || queries.Load() != 0 {
		t.Fatalf("pruning evicted a cached session: %d queries, %v", queries.Load(), err)
	}
	if _, err := service.Authenticate(ctx, header); err != nil {
		t.Fatalf("session missing after pruning: %v", err)
	}
	rows, err := service.Sessions(ctx, cachedAccountID, header)
	if err != nil || len(rows) != 2 || rows[0].ID != newerID || rows[1].ID != id || !rows[1].Current {
		t.Fatalf("sessions in sign-in order: %+v, %v", rows, err)
	}
}

func TestCredentialCacheDropsSessionLoadedDuringBulkRevoke(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	service := cachedAuthFixture(t)
	header, _ := issueCachedBearer(t, service)
	loaded, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	service.DB.Session.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			value, err := next.Query(ctx, query)
			once.Do(func() {
				close(loaded)
				select {
				case <-release:
				case <-ctx.Done():
				}
			})
			return value, err
		})
	}))
	result := make(chan error, 1)
	go func() {
		_, err := service.AuthenticateSession(ctx, header)
		result <- err
	}()
	select {
	case <-loaded:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	err := service.DB.Write(ctx, func(tx *ent.Tx) error {
		_, err := tx.Session.Delete().Where(session.AccountIDEQ(cachedAccountID)).Exec(ctx)
		return err
	})
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if !errors.Is(err, ErrCredentials) {
			t.Fatalf("bulk revoke allowed a stale session load: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
