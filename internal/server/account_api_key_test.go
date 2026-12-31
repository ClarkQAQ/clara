package server

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"clara/ent/cloud/apikey"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/selected/account/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"connectrpc.com/connect"
)

func TestAccountAPIKeyConnect(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		cfg := config.Env{Registration: true, SecretsConfigKey: testutil.SecretsConfigKey}
		accounts := auth.Service{DB: db, Config: cfg}
		site := httptest.NewServer((&Server{Context: Context{Auth: accounts}}).Handler(cfg))
		t.Cleanup(site.Close)
		client := cloudv1connect.NewCloudServiceClient(site.Client(), site.URL+"/api/rpc")

		const password = "test account password"
		admin, err := client.Register(ctx, connect.NewRequest(&v1.RegisterRequest{Email: "admin@example.test", Password: password}))
		if err != nil {
			t.Fatal(err)
		}
		const memberEmail = "member@example.test"
		member, err := client.CreateAccount(ctx, preferenceRequest(&v1.CreateAccountRequest{Email: memberEmail, Password: password}, admin.Msg.Token))
		if err != nil {
			t.Fatal(err)
		}
		signedIn, err := client.Login(ctx, connect.NewRequest(&v1.LoginRequest{Email: memberEmail, Password: password}))
		if err != nil {
			t.Fatal(err)
		}
		grant, _, err := accounts.Grant(ctx, "Bearer "+admin.Msg.Token, member.Msg.Account.Id)
		if err != nil {
			t.Fatal(err)
		}
		_, delegated, err := accounts.Redeem(ctx, grant)
		if err != nil {
			t.Fatal(err)
		}

		get := func(session string) *v1.GetAPIKeyResponse {
			t.Helper()
			key, err := client.GetAPIKey(ctx, preferenceRequest(&v1.GetAPIKeyRequest{}, session))
			if err != nil {
				t.Fatal(err)
			}
			if key.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(key.Msg.Token, "clara_") ||
				len(key.Msg.Token) != 70 || key.Msg.LastFour != key.Msg.Token[66:] || key.Msg.CreatedAt == 0 {
				t.Fatal("missing credential, invalid metadata, or cacheable response")
			}
			return key.Msg
		}
		adminKey := get(admin.Msg.Token).Token
		previous := get(signedIn.Msg.Token).Token
		lookup := func() *v1.GetAPIKeyResponse {
			t.Helper()
			key, err := client.GetAPIKey(ctx, preferenceRequest(&v1.GetAPIKeyRequest{ReadOnly: true}, signedIn.Msg.Token))
			if err != nil || key.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("read-only key lookup: %v", err)
			}
			return key.Msg
		}
		if key := lookup(); key.Token != previous || key.LastFour != previous[66:] {
			t.Fatal("read-only lookup did not return the current readable key")
		}
		if adminKey == previous || previous != get(delegated).Token {
			t.Fatal("the returned key does not belong to the active account")
		}
		if id, err := accounts.AuthenticateKey(ctx, "Bearer "+previous); err != nil || id != member.Msg.Account.Id {
			t.Fatalf("authenticate default key: %v", err)
		}
		if _, err := client.GetAPIKey(ctx, preferenceRequest(&v1.GetAPIKeyRequest{}, previous)); connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Fatal("relay credential unexpectedly authorized a settings read")
		}
		if _, err := client.RotateAPIKey(ctx, preferenceRequest(&v1.RotateAPIKeyRequest{}, previous)); connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Fatal("relay credential unexpectedly authorized a settings mutation")
		}

		rotated, err := client.RotateAPIKey(ctx, preferenceRequest(&v1.RotateAPIKeyRequest{}, delegated))
		if err != nil {
			t.Fatal(err)
		}
		if rotated.Header().Get("Cache-Control") != "no-store" || rotated.Msg.Token == previous ||
			rotated.Msg.Token != get(signedIn.Msg.Token).Token || rotated.Msg.Token != get(delegated).Token || get(admin.Msg.Token).Token != adminKey {
			t.Fatal("rotation did not replace only the active account's key")
		}
		if _, err := accounts.AuthenticateKey(ctx, "Bearer "+previous); !errors.Is(err, auth.ErrCredentials) {
			t.Fatal("the old key remained valid after rotation")
		}
		if id, err := accounts.AuthenticateKey(ctx, "Bearer "+rotated.Msg.Token); err != nil || id != member.Msg.Account.Id {
			t.Fatalf("authenticate rotated key: %v", err)
		}

		if _, err := db.APIKey.Update().Where(apikey.AccountIDEQ(member.Msg.Account.Id)).ClearCiphertext().Save(ctx); err != nil {
			t.Fatal(err)
		}
		legacy := rotated.Msg.Token
		if key := lookup(); key.Token != "" || key.LastFour != legacy[66:] || key.CreatedAt == 0 {
			t.Fatal("read-only lookup did not preserve digest-only key metadata")
		}
		if _, err := client.GetAPIKey(ctx, preferenceRequest(&v1.GetAPIKeyRequest{}, legacy)); connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Fatal("relay credential unexpectedly authorized replacement of a digest-only key")
		}
		if owner, err := accounts.AuthenticateKey(ctx, "Bearer "+legacy); err != nil || owner != member.Msg.Account.Id {
			t.Fatalf("digest-only key should authenticate before the first settings read: %v", err)
		}
		replacement := get(delegated).Token
		if replacement == legacy || replacement != get(signedIn.Msg.Token).Token || get(admin.Msg.Token).Token != adminKey {
			t.Fatal("the first settings read did not replace only the digest-only key")
		}
		if _, err := accounts.AuthenticateKey(ctx, "Bearer "+legacy); !errors.Is(err, auth.ErrCredentials) {
			t.Fatal("the digest-only key remained valid after replacement")
		}
		if owner, err := accounts.AuthenticateKey(ctx, "Bearer "+replacement); err != nil || owner != member.Msg.Account.Id {
			t.Fatalf("authenticate the automatically replaced key: %v", err)
		}
	})
}
