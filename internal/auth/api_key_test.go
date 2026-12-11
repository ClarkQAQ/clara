package auth

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/audit"
	"clara/internal/config"
	"clara/internal/db/ent"
	"clara/internal/db/ent/apikey"
	"clara/internal/db/entstore"
	"clara/internal/secret"
	"clara/internal/testutil"
	"fiatjaf.com/nostr"
)

func TestAccountAPIKeyCreation(t *testing.T) {
	testOIDCBackends(t, func(t *testing.T, databaseURL string) {
		ctx := t.Context()
		databaseConfig := entstore.Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL}
		store, err := entstore.Initialize(ctx, databaseConfig)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		service := Service{DB: store, Config: config.Env{
			Registration: true, SessionTTL: time.Hour, Nostr: true, SecretsConfigKey: testutil.SecretsConfigKey,
		}}
		owner, err := service.Register(ctx, "signup@example.test", oidcFixturePassword)
		if err != nil {
			t.Fatal(err)
		}
		member, err := service.Create(ctx, "created@example.test", oidcFixturePassword, audit.Actor{Identity: owner.ID})
		if err != nil {
			t.Fatal(err)
		}
		oidcID, _, err := service.oidcLogin(ctx, "issuer", oidcClaims{Subject: "subject", Email: "oidc-key@example.test", Verified: true}, "")
		if err != nil {
			t.Fatal(err)
		}
		nostrAccount, _, err := service.LoginNostr(ctx, nostr.KeyOne.Public().Hex(), digest("key signup"), time.Now().Add(time.Minute).UnixMilli(), "")
		if err != nil {
			t.Fatal(err)
		}
		tokens := make(map[string]string)
		for _, id := range []string{owner.ID, member.ID, oidcID, nostrAccount.ID} {
			row, err := store.APIKey.Query().Where(apikey.AccountIDEQ(id)).Only(ctx)
			if err != nil {
				t.Fatalf("account creation did not assign a key for %s: %v", id, err)
			}
			info := requireReadableAPIKey(t, service, id)
			if _, exists := tokens[info.Token]; exists {
				t.Fatal("accounts share a key")
			}
			tokens[info.Token] = id
			if row.ID != digest(info.Token) || len(row.Ciphertext) == 0 || bytes.Contains(row.Ciphertext, []byte(info.Token)) {
				t.Fatalf("expected one encrypted key with the token digest for %s", id)
			}
		}
		if err := store.APIKey.Create().SetID("duplicate").SetAccountID(owner.ID).SetCreatedAt(1).SetLastFour("abcd").Exec(ctx); !ent.IsConstraintError(err) {
			t.Fatalf("a second key for the same account was accepted: %v", err)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		reopened, err := entstore.Open(ctx, databaseConfig)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = reopened.Close() })
		service.DB = reopened
		for token, id := range tokens {
			if current := requireReadableAPIKey(t, service, id); current.Token != token {
				t.Fatalf("key for %s changed after reopening the database", id)
			}
		}
	})
}

func TestBackfillAndRotateAPIKeys(t *testing.T) {
	testOIDCBackends(t, func(t *testing.T, databaseURL string) {
		ctx := t.Context()
		service := nostrTestService(t, databaseURL)
		for _, id := range []string{"legacy", "missing"} {
			if err := testutil.Account(ctx, service.DB, id, id+"@example.test"); err != nil {
				t.Fatal(err)
			}
		}
		legacy := "clara_" + strings.Repeat("a", 64)
		if err := service.DB.APIKey.Create().SetID(digest(legacy)).SetAccountID("legacy").SetLastFour("aaaa").SetCreatedAt(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		results := make(chan error, 2)
		for range cap(results) {
			go func() { results <- service.BackfillAPIKeys(ctx) }()
		}
		for range cap(results) {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		if row, err := service.DB.APIKey.Query().Where(apikey.AccountIDEQ("missing")).Only(ctx); err != nil || len(row.Ciphertext) == 0 {
			t.Fatalf("startup backfill did not assign a readable key: %v", err)
		}
		missing := requireReadableAPIKey(t, service, "missing")
		if err := service.BackfillAPIKeys(ctx); err != nil {
			t.Fatal(err)
		}
		if requireReadableAPIKey(t, service, "missing") != missing {
			t.Fatal("backfill changed an existing readable key")
		}
		if row, err := service.DB.APIKey.Get(ctx, digest(legacy)); err != nil || row.LastFour != "aaaa" || row.CreatedAt != 1 || len(row.Ciphertext) != 0 {
			t.Fatalf("startup backfill changed a digest-only key: %v", err)
		}
		if id, err := service.AuthenticateKey(ctx, "Bearer "+legacy); err != nil || id != "legacy" {
			t.Fatalf("legacy key stopped authenticating after backfill: %s, %v", id, err)
		}
		misconfigured := service
		misconfigured.Config.SecretsConfigKey = ""
		if info, err := misconfigured.APIKey(ctx, "legacy"); !errors.Is(err, secret.ErrUnavailable) || info.Token != "" {
			t.Fatalf("expected first read to require the deployment encryption key: %v", err)
		}
		injected := errors.New("failed to store the replacement key")
		rejectCreates := true
		service.DB.APIKey.Use(func(next ent.Mutator) ent.Mutator {
			return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
				if rejectCreates && mutation.Op().Is(ent.OpCreate) {
					return nil, injected
				}
				return next.Mutate(ctx, mutation)
			})
		})
		if info, err := service.APIKey(ctx, "legacy"); !errors.Is(err, injected) || info.Token != "" {
			t.Fatalf("failed replacement returned a key or hid the error: %v", err)
		}
		if exists, err := service.DB.APIKey.Query().Where(apikey.IDEQ(digest(legacy))).Exist(ctx); err != nil || !exists {
			t.Fatalf("failed replacement deleted the legacy row: %v", err)
		}
		if _, err := service.AuthenticateKey(ctx, "Bearer "+legacy); err != nil {
			t.Fatalf("failed replacement revoked the existing key: %v", err)
		}
		rejectCreates = false
		type read struct {
			info KeyInfo
			err  error
		}
		var completedLookups atomic.Int32
		bothReadLegacy := make(chan struct{})
		service.DB.APIKey.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
			return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
				value, err := next.Query(ctx, query)
				switch completedLookups.Add(1) {
				case 1:
					select {
					case <-bothReadLegacy:
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				case 2:
					close(bothReadLegacy)
				}
				return value, err
			})
		}))
		reads := make(chan read, 2)
		readContext, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		for range cap(reads) {
			go func() {
				info, err := service.APIKey(readContext, "legacy")
				reads <- read{info: info, err: err}
			}()
		}
		firstRead, secondRead := <-reads, <-reads
		if firstRead.err != nil || secondRead.err != nil || firstRead.info != secondRead.info || firstRead.info.Token == legacy {
			t.Fatalf("concurrent first reads did not return one replacement: %v, %v", firstRead.err, secondRead.err)
		}
		readable := requireReadableAPIKey(t, service, "legacy")
		if readable != firstRead.info {
			t.Fatal("repeated read changed the replacement key")
		}
		if _, err := service.AuthenticateKey(ctx, "Bearer "+legacy); !errors.Is(err, ErrCredentials) {
			t.Fatalf("warm cached key accepted after the first read: %v", err)
		}
		actor := audit.Actor{Identity: "legacy"}
		type rotation struct {
			token string
			err   error
		}
		rotations := make(chan rotation, 2)
		for range cap(rotations) {
			go func() {
				token, _, err := service.RotateKey(ctx, actor)
				rotations <- rotation{token: token, err: err}
			}()
		}
		first, second := <-rotations, <-rotations
		if first.err != nil || second.err != nil || first.token == second.token {
			t.Fatalf("concurrent rotations did not issue distinct keys: %v, %v", first.err, second.err)
		}
		current := requireReadableAPIKey(t, service, "legacy")
		if current.Token != first.token && current.Token != second.token {
			t.Fatal("concurrent rotations did not leave a readable key")
		}
		for _, token := range []string{readable.Token, first.token, second.token} {
			if token == current.Token {
				continue
			}
			if _, err := service.AuthenticateKey(ctx, "Bearer "+token); !errors.Is(err, ErrCredentials) {
				t.Fatalf("replaced key still authenticates after concurrent rotation: %v", err)
			}
		}
		if count, err := service.DB.APIKey.Query().Count(ctx); err != nil || count != 2 {
			t.Fatalf("expected one key per account after backfill and rotation, got %d, %v", count, err)
		}
	})
}

func TestReadRepairsMissingAndUnreadableAPIKey(t *testing.T) {
	testOIDCBackends(t, func(t *testing.T, databaseURL string) {
		ctx := t.Context()
		service := nostrTestService(t, databaseURL)
		const accountID = "missing"
		if err := testutil.Account(ctx, service.DB, accountID, "missing@example.test"); err != nil {
			t.Fatal(err)
		}
		current := requireReadableAPIKey(t, service, accountID)
		box, err := service.apiKeyBox()
		if err != nil {
			t.Fatal(err)
		}
		wrongToken, err := box.SealText(apiKeyScope(accountID), "clara_"+strings.Repeat("a", 64))
		if err != nil {
			t.Fatal(err)
		}
		for _, ciphertext := range [][]byte{{1}, wrongToken} {
			if err := service.DB.APIKey.UpdateOneID(digest(current.Token)).SetCiphertext(ciphertext).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			replacement := requireReadableAPIKey(t, service, accountID)
			if replacement.Token == current.Token {
				t.Fatal("first read did not replace an unreadable key")
			}
			if _, err := service.AuthenticateKey(ctx, "Bearer "+current.Token); !errors.Is(err, ErrCredentials) {
				t.Fatalf("unreadable key still authenticates after replacement: %v", err)
			}
			current = replacement
		}
	})
}

func requireReadableAPIKey(t *testing.T, service Service, id string) KeyInfo {
	t.Helper()
	info, err := service.APIKey(t.Context(), id)
	if err != nil || !strings.HasPrefix(info.Token, "clara_") || len(info.Token) != 70 ||
		info.LastFour != info.Token[len(info.Token)-4:] || info.CreatedAt <= 0 {
		t.Fatalf("expected a readable API key for %s: %v", id, err)
	}
	if accountID, err := service.AuthenticateKey(t.Context(), "Bearer "+info.Token); err != nil || accountID != id {
		t.Fatalf("the displayed key for %s authenticated as %s: %v", id, accountID, err)
	}
	return info
}
