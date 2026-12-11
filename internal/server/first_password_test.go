package server

import (
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"clara/internal/auth"
	"clara/internal/config"
	"clara/internal/db/ent/session"
	"clara/internal/db/entstore"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/testutil"
	"connectrpc.com/connect"
)

func TestFirstPasswordRequiresRecentlyVerifiedDirectSession(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, store *entstore.Store) {
		ctx := t.Context()
		cfg := config.Env{Registration: true, SessionTTL: time.Hour, SecretsConfigKey: testutil.SecretsConfigKey}
		app := &Server{Auth: auth.Service{DB: store, Config: cfg}}
		site := httptest.NewServer(app.Handler(cfg))
		t.Cleanup(site.Close)
		client := cloudv1connect.NewCloudServiceClient(site.Client(), site.URL+"/api/rpc")
		const email = "passwordless@example.test"
		owner := seedServerAccount(t, ctx, store, email, false)
		issue := func(id string) string {
			t.Helper()
			token, err := app.Auth.Issue(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			return token
		}
		requireReason := func(err error, code connect.Code, reason string) {
			t.Helper()
			var wire *connect.Error
			if !errors.As(err, &wire) || wire.Code() != code {
				t.Fatalf("expected %s (%s), got %v", code, reason, err)
			}
			for _, detail := range wire.Details() {
				value, _ := detail.Value()
				if item, ok := value.(*v1.ErrorDetail); ok && item.Reason == reason {
					return
				}
			}
			t.Fatalf("expected reason %s, got %v", reason, err)
		}
		change := func(token, oldPassword, newPassword string) error {
			_, err := client.ChangePassword(ctx, preferenceRequest(&v1.ChangePasswordRequest{OldPassword: oldPassword, NewPassword: newPassword}, token))
			return err
		}
		const password = "new fixture password"
		current := issue(owner.ID)
		state, err := client.GetAccountSecurity(ctx, preferenceRequest(&v1.GetAccountSecurityRequest{}, current))
		if err != nil || state.Msg.HasPassword || state.Msg.RecentlyVerified {
			t.Fatalf("initial security state: %v, %v", state, err)
		}
		requireReason(change(current, "", password), connect.CodeFailedPrecondition, "security_verification_required")

		withoutEmail := seedServerAccount(t, ctx, store, "", false)
		requireReason(change(issue(withoutEmail.ID), "", password), connect.CodeFailedPrecondition, "password_email_required")
		admin := seedServerAccount(t, ctx, store, "admin@example.test", true)
		grant, _, err := app.Auth.Grant(ctx, "Bearer "+issue(admin.ID), owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		_, delegated, err := app.Auth.Redeem(ctx, grant)
		if err != nil {
			t.Fatal(err)
		}
		requireReason(change(delegated, "", password), connect.CodePermissionDenied, "delegated_session_forbidden")

		// Mark the current direct session as verified as a passkey, Nostr or OIDC reauthentication would.
		if err := store.Session.Update().Where(session.AccountIDEQ(owner.ID), session.OriginIDEQ("")).
			SetSecurityVerifiedAt(time.Now().Add(-6 * time.Minute).UnixMilli()).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		requireReason(change(current, "", password), connect.CodeFailedPrecondition, "security_verification_required")
		if err := store.Session.Update().Where(session.AccountIDEQ(owner.ID), session.OriginIDEQ("")).
			SetSecurityVerifiedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		other := issue(owner.ID)
		requireReason(change(current, "", "short"), connect.CodeUnauthenticated, "credentials_invalid")
		requireReason(change(current, "unexpected password", password), connect.CodeUnauthenticated, "credentials_invalid")

		type attempt struct {
			password string
			err      error
		}
		results := make(chan attempt, 2)
		for _, candidate := range []string{password, "another fixture password"} {
			go func() { results <- attempt{candidate, change(current, "", candidate)} }()
		}
		var winner, loser string
		for range 2 {
			result := <-results
			if result.err == nil {
				winner = result.password
			} else {
				requireReason(result.err, connect.CodeUnauthenticated, "credentials_invalid")
				loser = result.password
			}
		}
		if winner == "" || loser == "" {
			t.Fatal("concurrent first password requests did not have exactly one winner")
		}
		state, err = client.GetAccountSecurity(ctx, preferenceRequest(&v1.GetAccountSecurityRequest{}, current))
		if err != nil || !state.Msg.HasPassword {
			t.Fatalf("password state after setup: %v, %v", state, err)
		}
		for _, token := range []string{other, delegated} {
			_, err := client.GetAccount(ctx, preferenceRequest(&v1.GetAccountRequest{}, token))
			requireReason(err, connect.CodeUnauthenticated, "credentials_invalid")
		}
		if result, err := client.Login(ctx, connect.NewRequest(&v1.LoginRequest{Email: email, Password: winner})); err != nil || result.Msg.Token == "" {
			t.Fatalf("sign in with the first password: %v", err)
		}
		_, err = client.Login(ctx, connect.NewRequest(&v1.LoginRequest{Email: email, Password: loser}))
		requireReason(err, connect.CodeUnauthenticated, "credentials_invalid")
		if err := change(current, winner, "replacement fixture password"); err != nil {
			t.Fatalf("change existing password: %v", err)
		}
	})
}
