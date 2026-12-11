package auth

import (
	"errors"
	"testing"
	"time"

	"clara/internal/audit"
	"clara/internal/config"
	"clara/internal/db/ent"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/run"
	"clara/internal/db/entstore"
	"clara/internal/testutil"
	"clara/internal/testutil/postgresfixture"
)

func TestEntAuthentication(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		exerciseEntAuthentication(t, entstore.Config{DataRoot: t.TempDir()})
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		exerciseEntAuthentication(t, entstore.Config{DataRoot: t.TempDir(), DatabaseURL: postgresfixture.DSN(t)})
	})
}

func exerciseEntAuthentication(t *testing.T, databaseConfig entstore.Config) {
	t.Helper()
	ctx := t.Context()
	store, err := entstore.Initialize(ctx, databaseConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	service := Service{DB: store, Config: config.Env{Registration: true, SessionTTL: time.Hour, SecretsConfigKey: testutil.SecretsConfigKey}}
	type signup struct {
		value *ent.Account
		err   error
	}
	results := make(chan signup, 2)
	for _, email := range []string{"first@example.test", "second@example.test"} {
		go func(email string) {
			value, err := service.Register(ctx, email, "demo password")
			results <- signup{value, err}
		}(email)
	}
	var owner, member *ent.Account
	for range 2 {
		result := <-results
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.value.Admin {
			owner = result.value
		} else {
			member = result.value
		}
	}
	if owner == nil || member == nil {
		t.Fatal("concurrent signups did not select exactly one first administrator")
	}
	if _, err := service.Register(ctx, member.Email, "demo password"); !errors.Is(err, ErrEmailInUse) {
		t.Fatalf("duplicate signup = %v", err)
	}
	if _, err := service.Login(ctx, owner.Email, "demo password"); err != nil {
		t.Fatal(err)
	}
	ownerToken, err := service.Issue(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	ownerHeader := "Bearer " + ownerToken
	actor, err := service.Actor(ctx, ownerHeader, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Edit(ctx, actor, Edit{ID: owner.ID, Email: owner.Email, Enabled: true}); !errors.Is(err, ErrProtected) {
		t.Fatalf("administrator demotion = %v", err)
	}
	key, _, err := service.RotateKey(ctx, actor)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := service.AuthenticateKey(ctx, "Bearer "+key); err != nil || id != owner.ID {
		t.Fatalf("API authentication = %s, %v", id, err)
	}
	if _, _, err := service.RotateKey(ctx, actor); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AuthenticateKey(ctx, "Bearer "+key); !errors.Is(err, ErrCredentials) {
		t.Fatalf("previous API key remains valid: %v", err)
	}
	grant, _, err := service.Grant(ctx, ownerHeader, member.ID)
	if err != nil {
		t.Fatal(err)
	}
	type redemption struct {
		account *ent.Account
		token   string
		err     error
	}
	attempts := make(chan redemption, 2)
	for range 2 {
		go func() {
			value, token, err := service.Redeem(ctx, grant)
			attempts <- redemption{value, token, err}
		}()
	}
	var memberHeader string
	var rejects int
	for range 2 {
		result := <-attempts
		if errors.Is(result.err, ErrCredentials) {
			rejects++
			continue
		}
		if result.err != nil || result.account.ID != member.ID {
			t.Fatalf("grant redemption: %v, %v", result.account, result.err)
		}
		memberHeader = "Bearer " + result.token
	}
	if rejects != 1 || memberHeader == "" {
		t.Fatal("login link was not consumed exactly once")
	}
	delegated, err := service.Actor(ctx, memberHeader, member.ID)
	if err != nil || delegated.Origin != owner.ID {
		t.Fatalf("delegated session: %v, %v", delegated, err)
	}

	if err := store.Conversation.Create().SetID("chat").SetAccountID(member.ID).
		SetTitle("test chat").SetKind(conversation.KindOrdinary).SetUpdatedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Run.Create().SetID("queued").SetConversationID("chat").
		SetKind(run.KindOrdinary).SetState(run.StateQueued).SetSequence(1).SetStartedAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.ChannelDelivery.Create().SetID("delivery").SetTurnID("queued").SetBindingID("channel").
		SetSequence(1).SetCredential([]byte{1}).SetBody("pending delivery").SetReplyKey("").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := service.Delete(ctx, actor, member.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("deleting account with active run: %v", err)
	}
	if err := store.Run.UpdateOneID("queued").SetState(run.StateCompleted).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := service.Delete(ctx, actor, member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, memberHeader); !errors.Is(err, ErrCredentials) {
		t.Fatalf("deleted account session still valid: %v", err)
	}
	if _, err := service.AuthenticateSession(ctx, memberHeader); !errors.Is(err, ErrCredentials) {
		t.Fatalf("deleted account cached session still valid: %v", err)
	}
	if _, err := store.Run.Get(ctx, "queued"); !ent.IsNotFound(err) {
		t.Fatalf("deleted account left behind its run: %v", err)
	}
	if _, err := store.ChannelDelivery.Get(ctx, "delivery"); !ent.IsNotFound(err) {
		t.Fatalf("deleted account left behind its delivery: %v", err)
	}
	var deletion []audit.Entry
	err = audit.Entries(ctx, store, audit.Filter{Action: "account.delete"}, 51, func(value audit.Entry) error {
		deletion = append(deletion, value)
		return nil
	})
	if err != nil || len(deletion) != 1 || deletion[0].TargetName != member.Email || deletion[0].ActorName != owner.Email {
		t.Fatalf("account audit disappeared with its owner: %v, %v", deletion, err)
	}

	if _, _, err := service.oidcLogin(ctx, "issuer", oidcClaims{Subject: "collision", Email: owner.Email, Verified: true}, ""); !errors.Is(err, ErrCredentials) {
		t.Fatalf("OIDC linked an existing email: %v", err)
	}
	oidcID, _, err := service.oidcLogin(ctx, "issuer", oidcClaims{Subject: "subject", Email: "oidc@example.test", Verified: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	if actual, _, err := service.oidcLogin(ctx, "issuer", oidcClaims{Subject: "subject"}, ""); err != nil || actual != oidcID {
		t.Fatalf("existing OIDC subject lost identity: %q, %v", actual, err)
	}
}
