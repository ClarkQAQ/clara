package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	entaccount "clara-cloud/ent/account"
	"clara-cloud/internal/config"
	"clara-cloud/internal/testutil"
)

func TestOIDCFirstAccountIsAdministrator(t *testing.T) {
	const callbackURL = "http://localhost/api/oidc/fixture/callback"
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	var provider *httptest.Server
	provider = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var reply any
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			reply = map[string]any{
				"issuer": provider.URL, "authorization_endpoint": provider.URL + "/authorize",
				"token_endpoint": provider.URL + "/token", "jwks_uri": provider.URL + "/keys",
				"id_token_signing_alg_values_supported": []string{"RS256"},
			}
		case "/keys":
			reply = map[string]any{"keys": []map[string]string{{
				"kty": "RSA", "kid": "fixture", "alg": "RS256",
				"n": encode(key.N.Bytes()), "e": encode(big.NewInt(int64(key.E)).Bytes()),
			}}}
		case "/token":
			if redirect := r.FormValue("redirect_uri"); redirect != callbackURL {
				t.Errorf("token exchange redirect_uri = %q, want %q", redirect, callbackURL)
			}
			claims, err := json.Marshal(map[string]any{
				"iss": provider.URL, "aud": "fixture", "sub": "new-user",
				"nonce": r.FormValue("code"), "email": "oidc@example.test", "email_verified": true,
				"iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(),
			})
			if err != nil {
				t.Error(err)
				return
			}
			payload := encode([]byte(`{"alg":"RS256","kid":"fixture"}`)) + "." + encode(claims)
			hash := sha256.Sum256([]byte(payload))
			signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
			if err != nil {
				t.Error(err)
				return
			}
			reply = map[string]any{"access_token": "fixture", "token_type": "Bearer", "id_token": payload + "." + encode(signature)}
		default:
			http.NotFound(w, r)
			return
		}
		if err := json.NewEncoder(w).Encode(reply); err != nil {
			t.Error(err)
		}
	}))
	defer provider.Close()
	ctx := context.Background()
	store, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := config.Env{SessionTTL: time.Hour, PublicURL: "http://localhost", OIDCProviders: "fixture|" + provider.URL + "|fixture|secret"}
	service, err := NewOIDC(Service{DB: store, Config: cfg}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	start := httptest.NewRecorder()
	service.ServeHTTP(start, httptest.NewRequest(http.MethodGet, "/api/oidc/fixture/start", nil))
	redirect, err := start.Result().Location()
	if err != nil || start.Code != http.StatusFound {
		t.Fatalf("start: %d, %v", start.Code, err)
	}
	if uri := redirect.Query().Get("redirect_uri"); uri != callbackURL {
		t.Fatalf("authorization redirect_uri = %q, want %q", uri, callbackURL)
	}
	cookies := start.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != stateCookie || cookies[0].Path != "/api/oidc/" {
		t.Fatalf("unexpected OIDC state cookies: %v", cookies)
	}
	params := url.Values{"state": {redirect.Query().Get("state")}, "code": {redirect.Query().Get("nonce")}}
	callback := httptest.NewRequest(http.MethodGet, "/api/oidc/fixture/callback?"+params.Encode(), nil)
	callback.AddCookie(cookies[0])
	result := httptest.NewRecorder()
	service.ServeHTTP(result, callback)
	if result.Code != http.StatusFound {
		t.Fatalf("callback: %d %s", result.Code, result.Body.String())
	}
	destination, err := result.Result().Location()
	if err != nil || destination.Host != "localhost" || destination.Path != "" || !strings.HasPrefix(destination.Fragment, "auth=") {
		t.Fatalf("callback should return to the SPA: %v (%v)", destination, err)
	}
	expired := result.Result().Cookies()
	if len(expired) != 1 || expired[0].Name != stateCookie || expired[0].Path != cookies[0].Path || expired[0].MaxAge != -1 {
		t.Fatalf("OIDC state cookie was not cleared at its original path: %v", expired)
	}
	account, err := store.Account.Query().Where(entaccount.EmailEQ("oidc@example.test")).Only(ctx)
	if err != nil || !account.Admin || account.PasswordHash != "" {
		t.Fatalf("OIDC account: %v (%v)", account, err)
	}
}
