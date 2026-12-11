package server

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara/internal/auth"
	"clara/internal/config"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/run"
	"clara/internal/db/entstore"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/testutil"
	"connectrpc.com/connect"
)

func TestAccountNameAndSelfDeletion(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, store *entstore.Store) {
		ctx := t.Context()
		cfg := config.Env{Registration: true, SessionTTL: time.Hour, SecretsConfigKey: testutil.SecretsConfigKey}
		app := &Server{Auth: auth.Service{DB: store, Config: cfg}}
		site := httptest.NewServer(app.Handler(cfg))
		t.Cleanup(site.Close)
		client := cloudv1connect.NewCloudServiceClient(site.Client(), site.URL+"/api/rpc")
		const password = "test account password"
		register := func(email string) *v1.RegisterResponse {
			t.Helper()
			response, err := client.Register(ctx, connect.NewRequest(&v1.RegisterRequest{Email: email, Password: password}))
			if err != nil {
				t.Fatal(err)
			}
			return response.Msg
		}
		owner := register("owner@example.test")
		member := register("member@example.test")
		if owner.Account.DisplayName != "" || owner.Account.EffectiveDisplayName != "owner" ||
			asAccount(seedServerAccount(t, ctx, store, `multi@part@example.test`, false)).EffectiveDisplayName != "multi@part" {
			t.Fatal("name fallback did not use the final @")
		}
		if err := store.Account.UpdateOneID(member.Account.Id).SetDetailsLive(true).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		for _, account := range []*v1.RegisterResponse{owner, member} {
			result, err := client.UpdateAccountName(ctx, preferenceRequest(&v1.UpdateAccountNameRequest{DisplayName: "  小林  "}, account.Token))
			if err != nil || result.Msg.Account.DisplayName != "小林" || result.Msg.Account.EffectiveDisplayName != "小林" {
				t.Fatalf("save duplicate name: %v", err)
			}
		}
		if _, err := client.UpdateAccountName(ctx, preferenceRequest(&v1.UpdateAccountNameRequest{DisplayName: strings.Repeat("林", 81)}, member.Token)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("oversized name: %v", err)
		}
		if _, err := client.UpdateAccountName(ctx, preferenceRequest(&v1.UpdateAccountNameRequest{DisplayName: "line\nline"}, member.Token)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("control character in name: %v", err)
		}
		cleared, err := client.UpdateAccountName(ctx, preferenceRequest(&v1.UpdateAccountNameRequest{}, member.Token))
		if err != nil || cleared.Msg.Account.DisplayName != "" || cleared.Msg.Account.EffectiveDisplayName != "member" || !cleared.Msg.Account.DetailsLive {
			t.Fatalf("clear name: %v", err)
		}
		if _, err := client.GetAccount(ctx, preferenceRequest(&v1.GetAccountRequest{}, member.Token)); err != nil {
			t.Fatal(err)
		}

		remove := func(token string) error {
			_, err := client.DeleteOwnAccount(ctx, preferenceRequest(&v1.DeleteOwnAccountRequest{}, token))
			return err
		}
		verify := func(token string) {
			t.Helper()
			if _, err := client.VerifySecurityPassword(ctx, preferenceRequest(&v1.VerifySecurityPasswordRequest{Password: password}, token)); err != nil {
				t.Fatal(err)
			}
		}
		if err := remove(member.Token); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("deletion without verification: %v", err)
		}
		verify(owner.Token)
		if err := remove(owner.Token); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("last admin was deletable: %v", err)
		}
		verify(member.Token)
		if err := store.Conversation.Create().SetID("chat").SetAccountID(member.Account.Id).
			SetKind(conversation.KindOrdinary).SetTitle("Test chat").SetUpdatedAt(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := store.Run.Create().SetID("queued").SetConversationID("chat").SetKind(run.KindOrdinary).
			SetState(run.StateQueued).SetSequence(1).SetStartedAt(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := remove(member.Token); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("deletion with active run: %v", err)
		}
		if err := store.Run.UpdateOneID("queued").SetState(run.StateCompleted).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := store.WikiSpace.Create().SetID("space").SetOwnerID(member.Account.Id).SetName("Test space").
			SetDescription("").SetCreatedAt(1).SetUpdatedAt(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := remove(member.Token); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("deletion while owning a knowledge space: %v", err)
		}
		if err := store.WikiSpace.DeleteOneID("space").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := app.Auth.Promote(ctx, member.Account.Email); err != nil {
			t.Fatal(err)
		}
		grant, _, err := app.Auth.Grant(ctx, "Bearer "+member.Token, owner.Account.Id)
		if err != nil {
			t.Fatal(err)
		}
		_, delegate, err := app.Auth.Redeem(ctx, grant)
		if err != nil {
			t.Fatal(err)
		}
		if err := remove(delegate); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("deletion from delegated session: %v", err)
		}
		key, err := app.Auth.APIKey(ctx, member.Account.Id)
		if err != nil {
			t.Fatal(err)
		}
		if err := remove(member.Token); err != nil {
			t.Fatal(err)
		}
		for _, token := range []string{member.Token, delegate} {
			if _, err := client.GetAccount(ctx, preferenceRequest(&v1.GetAccountRequest{}, token)); connect.CodeOf(err) != connect.CodeUnauthenticated {
				t.Fatalf("deleted account's sessions are still active: %v", err)
			}
		}
		if _, err := app.Auth.AuthenticateKey(ctx, "Bearer "+key.Token); err == nil {
			t.Fatal("deleted account API key was not revoked")
		}
		if _, err := client.GetAccount(ctx, preferenceRequest(&v1.GetAccountRequest{}, owner.Token)); err != nil {
			t.Fatalf("unrelated account's session stopped working: %v", err)
		}
	})
}
