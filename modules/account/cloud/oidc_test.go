package auth

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/ent/cloud/oidcidentity"
	"clara/internal/apperror"
	"clara/internal/config"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/postgresfixture"
)

const (
	oidcFixtureOrigin   = "http://localhost:5173"
	oidcFixtureCallback = oidcPath + "fixture/callback"
	oidcFixtureEmail    = "oidc@example.test"
	oidcFixturePassword = "verified fixture password"
)

func TestOIDCFirstAccountIsAdministrator(t *testing.T) {
	auth, flow, provider := setupOIDCTest(t, "")
	objects, err := blob.New(t.Context(), auth.DB, config.Env{
		DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(objects.Close)
	flow.auth.Blobs = objects
	claims := signedOIDCClaims{subject: "new-user", email: oidcFixtureEmail, verified: true}
	result := oidcSignInForTest(t, flow, provider, claims, "Asia/Kathmandu", testBrowserID)
	fragment := oidcResultFragment(t, result)
	token, ok := strings.CutPrefix(fragment, "auth=")
	if !ok || len(token) != 64 {
		t.Fatal("callback did not issue an application session")
	}
	account, err := auth.Authenticate(t.Context(), "Bearer "+token)
	if err != nil || !account.Admin || account.PasswordHash != "" || account.Email != oidcFixtureEmail {
		t.Fatalf("OIDC account: %v (%v)", account, err)
	}
	cleared := result.Result().Cookies()
	if len(cleared) != 1 || cleared[0].Name != stateCookie || cleared[0].Path != oidcPath || cleared[0].MaxAge != -1 {
		t.Fatalf("OIDC state cookie was not cleared at its original path: %v", cleared)
	}
	zone, err := store.AccountTimezone(t.Context(), auth.DB.AccountPreference, account.ID)
	if err != nil || zone.String() != "Asia/Kathmandu" {
		t.Fatalf("initial account time zone = %v, %v", zone, err)
	}
	instructions := []struct {
		scope blob.Scope
		saved string
	}{
		{blob.Instructions, "Custom conversation instructions"},
		{blob.ResidentInstructions, ""},
	}
	for _, file := range instructions {
		files := objects.Scope(file.scope)
		body, revision, err := files.ReadVersion(t.Context(), account.ID, blob.InstructionsPath)
		if err != nil || len(body) == 0 || string(body) != blob.DefaultInstructions(file.scope) {
			t.Fatalf("incorrect initial defaults for %s: %v", file.scope, err)
		}
		if err := files.WriteIfMatch(t.Context(), account.ID, blob.InstructionsPath, []byte(file.saved), 0600, false, revision); err != nil {
			t.Fatal(err)
		}
	}
	result = oidcSignInForTest(t, flow, provider, claims, "Pacific/Honolulu", testBrowserID)
	if !strings.HasPrefix(oidcResultFragment(t, result), "auth=") {
		t.Fatal("existing identity could not sign in")
	}
	if _, err := auth.AuthenticateSession(t.Context(), "Bearer "+token); !errors.Is(err, ErrCredentials) {
		t.Fatalf("browser session replaced by OIDC login = %v", err)
	}
	zone, err = store.AccountTimezone(t.Context(), auth.DB.AccountPreference, account.ID)
	if err != nil || zone.String() != "Asia/Kathmandu" {
		t.Fatalf("time zone after signing in again = %v, %v", zone, err)
	}
	for _, file := range instructions {
		body, err := objects.Scope(file.scope).Read(t.Context(), account.ID, blob.InstructionsPath)
		if err != nil || string(body) != file.saved {
			t.Fatalf("signing in again did not preserve %s: %v", file.scope, err)
		}
	}
}

func TestOIDCNavigationFailureReturnsToTheWebApp(t *testing.T) {
	flow := &OIDC{providers: map[string]providerConfig{"fixture": {name: "fixture"}}}
	for _, test := range []struct {
		name, origin, mode, destination string
		redirect                        bool
	}{
		{name: "top-level navigation", origin: "https://clara.example.test", mode: "navigate", destination: "document", redirect: true},
		{name: "nested navigation", origin: oidcFixtureOrigin, mode: "navigate", destination: "iframe"},
		{name: "invalid origin", origin: "http://clara.example.test", mode: "navigate", destination: "document"},
		{name: "protocol request", origin: oidcFixtureOrigin},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, test.origin+oidcFixtureCallback, nil)
			request.Header.Set("Sec-Fetch-Mode", test.mode)
			request.Header.Set("Sec-Fetch-Dest", test.destination)
			result := sendOIDCCallback(flow, request)
			if test.redirect {
				if result.Code != http.StatusFound || result.Header().Get("Location") != "/#auth-error=oidc_sign_in_failed" {
					t.Fatalf("navigation failure returned %d with location %q", result.Code, result.Header().Get("Location"))
				}
				return
			}
			if result.Code != http.StatusBadRequest || result.Header().Get(apperror.HTTPCodeHeader) != "oidc_sign_in_failed" {
				t.Fatalf("protocol failure returned %d with headers %v", result.Code, result.Header())
			}
		})
	}
}

func TestOIDCCallbackRequiresStartingWebOrigin(t *testing.T) {
	_, flow, provider := setupOIDCTest(t, "")
	const origin = "https://clara.example.test:8443"
	start := httptest.NewRecorder()
	query := url.Values{"redirect_uri": {"https://other.example.test"}}
	flow.ServeHTTP(start, httptest.NewRequestWithContext(t.Context(), http.MethodGet, origin+oidcPath+"fixture/start?"+query.Encode(), nil))
	location, err := start.Result().Location()
	if start.Code != http.StatusFound || err != nil || location.Query().Get("redirect_uri") != origin+oidcFixtureCallback {
		t.Fatalf("authorization did not use the Web origin: %d %v (%v)", start.Code, location, err)
	}
	cookies := start.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure {
		t.Fatalf("HTTPS login did not set a Secure state cookie: %v", cookies)
	}
	claims := signedOIDCClaims{subject: "new-user", email: oidcFixtureEmail, verified: true}
	callback := provider.callback(t, location.String(), cookies[0], claims)
	for _, wrongOrigin := range []string{"https://other.example.test:8443", "https://clara.example.test:9443", "http://clara.example.test:8443"} {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, wrongOrigin+callback.URL.RequestURI(), nil)
		request.AddCookie(cookies[0])
		result := sendOIDCCallback(flow, request)
		if result.Code != http.StatusBadRequest || len(result.Result().Cookies()) != 0 {
			t.Fatalf("callback from %s received status %d and cookies %v", wrongOrigin, result.Code, result.Result().Cookies())
		}
	}
	result := sendOIDCCallback(flow, callback)
	if fragment := oidcResultFragment(t, result); !strings.HasPrefix(fragment, "auth=") {
		t.Fatalf("callback at the starting origin did not sign in: %q", fragment)
	}
	cleared := result.Result().Cookies()
	if len(cleared) != 1 || !cleared[0].Secure || cleared[0].MaxAge != -1 {
		t.Fatalf("HTTPS callback did not clear the Secure state cookie: %v", cleared)
	}
}

func TestOIDCLinkAccount(t *testing.T) {
	testOIDCBackends(t, testOIDCLinkAccount)
}

func testOIDCLinkAccount(t *testing.T, databaseURL string) {
	t.Helper()
	auth, flow, provider := setupOIDCTest(t, databaseURL)
	ctx := t.Context()
	accountID, bearer := newOIDCTestAccount(t, auth, "member@example.test")
	otherID, otherBearer := newOIDCTestAccount(t, auth, "other@example.test")
	claims := signedOIDCClaims{subject: "oidc-subject", email: "member@example.test", verified: true}
	sameEmail := oidcSignInForTest(t, flow, provider, claims, "")
	if sameEmail.Code != http.StatusBadRequest {
		t.Fatalf("OIDC sign-in linked a matching email: %d", sameEmail.Code)
	}
	if _, _, err := flow.BeginLink(ctx, bearer, "fixture", ""); !errors.Is(err, ErrSecurityVerification) {
		t.Fatalf("link without security verification: %v", err)
	}
	for _, header := range []string{bearer, otherBearer} {
		if err := auth.VerifySecurityPassword(ctx, header, oidcFixturePassword); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := flow.BeginLink(ctx, bearer, "fixture", "https://clara.example.test/path"); !errors.Is(err, ErrOIDCOrigin) {
		t.Fatalf("link with an invalid Web origin: %v", err)
	}
	claims.email = oidcFixtureEmail
	destination, cookie, err := flow.BeginLink(ctx, bearer, "fixture", oidcFixtureOrigin)
	if err != nil {
		t.Fatal(err)
	}
	request := provider.callback(t, destination, cookie, claims)
	if got := oidcResultFragment(t, sendOIDCCallback(flow, request)); got != "account-security=linked" {
		t.Fatalf("link callback status: %q", got)
	}
	if replay := sendOIDCCallback(flow, request); replay.Code != http.StatusBadRequest {
		t.Fatalf("replayed link callback: %d", replay.Code)
	}
	if got := linkOIDCForTest(t, flow, provider, bearer, claims); got != "account-security=linked" {
		t.Fatalf("idempotent link callback status: %q", got)
	}
	if got := linkOIDCForTest(t, flow, provider, otherBearer, claims); got != "account-security=link-conflict" {
		t.Fatalf("cross-account link callback status: %q", got)
	}
	otherClaims := signedOIDCClaims{subject: "second-subject", email: "second@example.test", verified: true}
	if got := linkOIDCForTest(t, flow, provider, bearer, otherClaims); got != "account-security=link-conflict" {
		t.Fatalf("second link for same issuer: %q", got)
	}
	identities, err := auth.DB.OIDCIdentity.Query().All(ctx)
	if err != nil || len(identities) != 1 || identities[0].AccountID != accountID || identities[0].Subject != claims.subject {
		t.Fatalf("unexpected linked identities: %v (%v)", identities, err)
	}
	current, err := auth.Authenticate(ctx, bearer)
	if err != nil || current.ID != accountID || current.Email != "member@example.test" {
		t.Fatalf("link replaced the account or email: %v (%v)", current, err)
	}
	if sessions, err := auth.DB.Session.Query().Count(ctx); err != nil || sessions != 2 {
		t.Fatalf("link changed the session count: %d (%v)", sessions, err)
	}
	login := oidcSignInForTest(t, flow, provider, signedOIDCClaims{subject: claims.subject}, "")
	token, ok := strings.CutPrefix(oidcResultFragment(t, login), "auth=")
	if !ok {
		t.Fatal("linked identity did not sign in")
	}
	if signedIn, err := auth.Authenticate(ctx, "Bearer "+token); err != nil || signedIn.ID != accountID {
		t.Fatalf("linked sign-in landed on a different account: %v (%v)", signedIn, err)
	}
	id := strconv.FormatInt(identities[0].ID, 10)
	if err := auth.RemoveOIDCIdentity(ctx, otherBearer, id, "", flow.Issuers()); err != nil {
		t.Fatal(err)
	}
	if unchanged, err := auth.DB.OIDCIdentity.Query().Where(oidcidentity.AccountIDEQ(accountID)).Exist(ctx); err != nil || !unchanged {
		t.Fatalf("unlinked a different account's identity: %v (%v)", unchanged, err)
	}
	if err := auth.RemoveOIDCIdentity(ctx, bearer, id, "", flow.Issuers()); err != nil {
		t.Fatal(err)
	}
	if exists, err := auth.DB.OIDCIdentity.Query().Where(oidcidentity.AccountIDIn(accountID, otherID)).Exist(ctx); err != nil || exists {
		t.Fatalf("removed identity was still linked: %v (%v)", exists, err)
	}
}

func TestOIDCLinkRejectsInvalidAttempt(t *testing.T) {
	testOIDCBackends(t, testOIDCLinkRejectsInvalidAttempt)
}

func testOIDCLinkRejectsInvalidAttempt(t *testing.T, databaseURL string) {
	t.Helper()
	auth, flow, provider := setupOIDCTest(t, databaseURL)
	ctx := t.Context()
	_, bearer := newOIDCTestAccount(t, auth, "member@example.test")
	if err := auth.VerifySecurityPassword(ctx, bearer, oidcFixturePassword); err != nil {
		t.Fatal(err)
	}
	claims := signedOIDCClaims{subject: "oidc-subject", email: oidcFixtureEmail, verified: true}
	for _, item := range []struct {
		name       string
		alter      func(attempt) attempt
		wantCode   int
		wantResult string
	}{
		{
			name: "expired challenge", wantCode: http.StatusBadRequest,
			alter: func(value attempt) attempt {
				value.expires = time.Now().Add(-time.Second)
				return value
			},
		},
		{
			name: "wrong provider", wantCode: http.StatusBadRequest,
			alter: func(value attempt) attempt {
				value.name = "other"
				return value
			},
		},
		{
			name: "wrong PKCE verifier", wantCode: http.StatusFound, wantResult: "account-security=link-error",
			alter: func(value attempt) attempt {
				value.verifier = strings.Repeat("x", 43)
				return value
			},
		},
		{
			name: "wrong nonce", wantCode: http.StatusFound, wantResult: "account-security=link-error",
			alter: func(value attempt) attempt {
				value.nonce = strings.Repeat("x", 43)
				return value
			},
		},
	} {
		t.Run(item.name, func(t *testing.T) {
			destination, cookie, err := flow.BeginLink(ctx, bearer, "fixture", oidcFixtureOrigin)
			if err != nil {
				t.Fatal(err)
			}
			request := provider.callback(t, destination, cookie, claims)
			flow.mu.Lock()
			flow.attempts[cookie.Value] = item.alter(flow.attempts[cookie.Value])
			flow.mu.Unlock()
			result := sendOIDCCallback(flow, request)
			if result.Code != item.wantCode {
				t.Fatalf("invalid callback status: %d, want %d", result.Code, item.wantCode)
			}
			if item.wantResult != "" && oidcResultFragment(t, result) != item.wantResult {
				t.Fatalf("invalid callback location: %s", result.Header().Get("Location"))
			}
		})
	}
	destination, cookie, err := flow.BeginLink(ctx, bearer, "fixture", oidcFixtureOrigin)
	if err != nil {
		t.Fatal(err)
	}
	wrongCookie := *cookie
	wrongCookie.Value = strings.Repeat("z", 43)
	if result := sendOIDCCallback(flow, provider.callback(t, destination, &wrongCookie, claims)); result.Code != http.StatusBadRequest {
		t.Fatalf("callback with mismatched state cookie: %d", result.Code)
	}
	if err := auth.Revoke(ctx, bearer); err != nil {
		t.Fatal(err)
	}
	result := sendOIDCCallback(flow, provider.callback(t, destination, cookie, claims))
	if got := oidcResultFragment(t, result); got != "account-security=link-error" {
		t.Fatalf("link completed after revocation: %q", got)
	}
	if anyIdentities, err := auth.DB.OIDCIdentity.Query().Exist(ctx); err != nil || anyIdentities {
		t.Fatalf("invalid callbacks registered identities: %v (%v)", anyIdentities, err)
	}
}

func TestOIDCReauthRequiresFreshBoundIdentity(t *testing.T) {
	testOIDCBackends(t, testOIDCReauthRequiresFreshBoundIdentity)
}

func testOIDCReauthRequiresFreshBoundIdentity(t *testing.T, databaseURL string) {
	t.Helper()
	auth, flow, provider := setupOIDCTest(t, databaseURL)
	ctx := t.Context()
	claims := signedOIDCClaims{subject: "linked-subject", email: oidcFixtureEmail, verified: true}
	result := oidcSignInForTest(t, flow, provider, claims, "")
	token, ok := strings.CutPrefix(oidcResultFragment(t, result), "auth=")
	if !ok {
		t.Fatal("OIDC fixture login returned no session")
	}
	bearer := "Bearer " + token
	_, otherBearer := newOIDCTestAccount(t, auth, "another@example.test")
	if _, _, err := flow.BeginReauth(ctx, otherBearer, "fixture", ""); !errors.Is(err, ErrOIDCProvider) {
		t.Fatalf("reauthentication with a provider not linked to this account: %v", err)
	}
	if _, _, err := flow.BeginReauth(ctx, bearer, "fixture", ""); !errors.Is(err, ErrOIDCOrigin) {
		t.Fatalf("reauthentication without a Web origin: %v", err)
	}
	for name, invalid := range map[string]signedOIDCClaims{
		"missing auth time": {subject: claims.subject},
		"stale auth time":   {subject: claims.subject, authTime: time.Now().Add(-time.Hour).Unix()},
		"future auth time":  {subject: claims.subject, authTime: time.Now().Add(time.Hour).Unix()},
		"wrong subject":     {subject: "different-subject", authTime: time.Now().Unix()},
		"wrong issuer":      {subject: claims.subject, authTime: time.Now().Unix(), issuer: "https://other.example.test"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := verifyOIDCForTest(t, flow, provider, bearer, invalid); got != "account-security=verify-error" {
				t.Fatalf("accepted invalid reauthentication: %q", got)
			}
			if state, err := auth.SecurityState(ctx, bearer); err != nil || state.RecentlyVerified {
				t.Fatalf("marked unverified session: %+v (%v)", state, err)
			}
		})
	}
	if got := verifyOIDCForTest(t, flow, provider, bearer, signedOIDCClaims{subject: claims.subject, authTime: time.Now().Unix()}); got != "account-security=verified" {
		t.Fatalf("fresh reauthentication status: %q", got)
	}
	state, err := auth.SecurityState(ctx, bearer)
	if err != nil || !state.RecentlyVerified || state.HasPassword {
		t.Fatalf("fresh OIDC session state: %+v (%v)", state, err)
	}
	identity, err := auth.DB.OIDCIdentity.Query().Where(oidcidentity.AccountIDEQ(state.AccountID)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(identity.ID, 10)
	if err := auth.RemoveOIDCIdentity(ctx, bearer, id, "", flow.Issuers()); !errors.Is(err, ErrLastLoginMethod) {
		t.Fatalf("unlinked the only available login method: %v", err)
	}
	if kept, err := auth.DB.OIDCIdentity.Query().Where(oidcidentity.IDEQ(identity.ID)).Exist(ctx); err != nil || !kept {
		t.Fatalf("last identity was removed: %v (%v)", kept, err)
	}
}

func testOIDCBackends(t *testing.T, run func(*testing.T, string)) {
	t.Helper()
	t.Run("SQLite", func(t *testing.T) { run(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { run(t, postgresfixture.DSN(t)) })
}

func setupOIDCTest(t *testing.T, databaseURL string) (Service, *OIDC, *oidcFixture) {
	t.Helper()
	provider := newOIDCFixture(t)
	db, err := store.Initialize(t.Context(), store.Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cfg := config.Env{Registration: true, SecretsConfigKey: testutil.SecretsConfigKey, OIDCProviders: "fixture|" + provider.server.URL + "|fixture|secret"}
	auth := Service{DB: db, Config: cfg}
	flow, err := NewOIDC(auth, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return auth, flow, provider
}

func newOIDCTestAccount(t *testing.T, auth Service, email string) (string, string) {
	t.Helper()
	account, err := auth.Register(t.Context(), email, oidcFixturePassword)
	if err != nil {
		t.Fatal(err)
	}
	token, err := auth.Issue(t.Context(), account.ID)
	if err != nil {
		t.Fatal(err)
	}
	return account.ID, "Bearer " + token
}

func oidcSignInForTest(t *testing.T, flow *OIDC, provider *oidcFixture, claims signedOIDCClaims, timezone string, browserIDs ...string) *httptest.ResponseRecorder {
	t.Helper()
	start := httptest.NewRecorder()
	startURL := oidcFixtureOrigin + oidcPath + "fixture/start"
	query := url.Values{}
	if timezone != "" {
		query.Set("timezone", timezone)
	}
	if len(browserIDs) > 0 {
		query.Set("browser_id", browserIDs[0])
	}
	if len(query) > 0 {
		startURL += "?" + query.Encode()
	}
	flow.ServeHTTP(start, httptest.NewRequestWithContext(t.Context(), http.MethodGet, startURL, nil))
	location, err := start.Result().Location()
	if start.Code != http.StatusFound || err != nil || location.Query().Get("redirect_uri") != oidcFixtureOrigin+oidcFixtureCallback {
		t.Fatalf("OIDC flow did not start with the loopback origin: %d %v (%v)", start.Code, location, err)
	}
	cookies := start.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != stateCookie || cookies[0].Path != oidcPath || !cookies[0].HttpOnly || cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected OIDC state cookies: %v", cookies)
	}
	return sendOIDCCallback(flow, provider.callback(t, location.String(), cookies[0], claims))
}

func linkOIDCForTest(t *testing.T, flow *OIDC, provider *oidcFixture, bearer string, claims signedOIDCClaims) string {
	t.Helper()
	destination, cookie, err := flow.BeginLink(t.Context(), bearer, "fixture", oidcFixtureOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return oidcResultFragment(t, sendOIDCCallback(flow, provider.callback(t, destination, cookie, claims)))
}

func verifyOIDCForTest(t *testing.T, flow *OIDC, provider *oidcFixture, bearer string, claims signedOIDCClaims) string {
	t.Helper()
	destination, cookie, err := flow.BeginReauth(t.Context(), bearer, "fixture", oidcFixtureOrigin)
	if err != nil {
		t.Fatal(err)
	}
	request, err := url.Parse(destination)
	if err != nil || request.Query().Get("max_age") != "0" || request.Query().Get("prompt") != "login" {
		t.Fatalf("authorization did not request fresh authentication: %v (%v)", request, err)
	}
	return oidcResultFragment(t, sendOIDCCallback(flow, provider.callback(t, destination, cookie, claims)))
}

func sendOIDCCallback(flow *OIDC, request *http.Request) *httptest.ResponseRecorder {
	result := httptest.NewRecorder()
	flow.ServeHTTP(result, request)
	return result
}

func oidcResultFragment(t *testing.T, result *httptest.ResponseRecorder) string {
	t.Helper()
	destination, err := result.Result().Location()
	if result.Code != http.StatusFound || err != nil || destination.Scheme != "" || destination.Host != "" || destination.Path != "/" {
		t.Fatalf("OIDC callback did not return to the SPA: %d %v (%v)", result.Code, destination, err)
	}
	return destination.Fragment
}

type oidcFixture struct {
	server *httptest.Server
	mu     sync.Mutex
	codes  map[string]oidcFixtureCode
}

type oidcFixtureCode struct {
	challenge, nonce string
	redirectURI      string
	claims           signedOIDCClaims
}

type signedOIDCClaims struct {
	subject, email, issuer string
	verified               bool
	authTime               int64
}

func newOIDCFixture(t *testing.T) *oidcFixture {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	fixture := &oidcFixture{codes: make(map[string]oidcFixtureCode)}
	fixture.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		issuer := "http://" + r.Host
		w.Header().Set("Content-Type", "application/json")
		var reply any
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			reply = map[string]any{
				"issuer": issuer, "authorization_endpoint": issuer + "/authorize",
				"token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys",
				"id_token_signing_alg_values_supported": []string{"RS256"},
			}
		case "/keys":
			reply = map[string]any{"keys": []map[string]string{{
				"kty": "RSA", "kid": "fixture", "alg": "RS256",
				"n": encode(key.N.Bytes()), "e": encode(big.NewInt(int64(key.E)).Bytes()),
			}}}
		case "/token":
			code := r.FormValue("code")
			fixture.mu.Lock()
			grant, ok := fixture.codes[code]
			delete(fixture.codes, code)
			fixture.mu.Unlock()
			verifier := r.FormValue("code_verifier")
			challenge := sha256.Sum256([]byte(verifier))
			if !ok || verifier == "" || grant.challenge != encode(challenge[:]) || r.FormValue("redirect_uri") != grant.redirectURI {
				w.WriteHeader(http.StatusBadRequest)
				reply = map[string]string{"error": "invalid_grant"}
				break
			}
			claims := map[string]any{
				"iss": issuer, "aud": "fixture", "sub": grant.claims.subject, "nonce": grant.nonce,
				"email": grant.claims.email, "email_verified": grant.claims.verified,
				"iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(),
			}
			if grant.claims.issuer != "" {
				claims["iss"] = grant.claims.issuer
			}
			if grant.claims.authTime != 0 {
				claims["auth_time"] = grant.claims.authTime
			}
			payload, err := json.Marshal(claims)
			if err != nil {
				t.Error(err)
				return
			}
			signed := encode([]byte(`{"alg":"RS256","kid":"fixture"}`)) + "." + encode(payload)
			hash := sha256.Sum256([]byte(signed))
			signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
			if err != nil {
				t.Error(err)
				return
			}
			reply = map[string]any{"access_token": "fixture", "token_type": "Bearer", "id_token": signed + "." + encode(signature)}
		default:
			http.NotFound(w, r)
			return
		}
		if err := json.NewEncoder(w).Encode(reply); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(fixture.server.Close)
	return fixture
}

func (f *oidcFixture) callback(t *testing.T, destination string, cookie *http.Cookie, claims signedOIDCClaims) *http.Request {
	t.Helper()
	redirect, err := url.Parse(destination)
	if err != nil || redirect.Scheme+"://"+redirect.Host != f.server.URL || redirect.Path != "/authorize" {
		t.Fatalf("unexpected authorization redirect: %v (%v)", redirect, err)
	}
	params := redirect.Query()
	challenge, nonce, state := params.Get("code_challenge"), params.Get("nonce"), params.Get("state")
	redirectURI := params.Get("redirect_uri")
	callbackURL, err := url.Parse(redirectURI)
	if len(challenge) != 43 || nonce == "" || state == "" || params.Get("code_challenge_method") != "S256" || err != nil || callbackURL.Host == "" || callbackURL.Path != oidcFixtureCallback {
		t.Fatal("authorization redirect did not contain the expected OAuth parameters")
	}
	code, err := randomValue()
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.codes[code] = oidcFixtureCode{challenge: challenge, nonce: nonce, redirectURI: redirectURI, claims: claims}
	f.mu.Unlock()
	returnURL := url.Values{"state": {state}, "code": {code}}
	callback := httptest.NewRequestWithContext(t.Context(), http.MethodGet, redirectURI+"?"+returnURL.Encode(), nil)
	callback.AddCookie(cookie)
	return callback
}
