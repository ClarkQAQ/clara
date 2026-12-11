package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"clara/internal/auth"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/secret"
	"clara/internal/testutil"
	"connectrpc.com/connect"
)

func TestBrowserLoginReplacesSession(t *testing.T) {
	ctx := t.Context()
	db, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cfg := config.Env{Registration: true, SessionTTL: time.Hour, SecretsConfigKey: testutil.SecretsConfigKey}
	app := &Server{Auth: auth.Service{DB: db, Config: cfg}}
	site := httptest.NewServer(app.Handler(cfg))
	t.Cleanup(site.Close)
	client := cloudv1connect.NewCloudServiceClient(site.Client(), site.URL+"/api/rpc")
	const email, password = "browser@example.test", "test account password"
	const browserID, otherID = "bd82580a-96fb-48ac-aab3-078bc1b089e9", "16858acb-4a0f-49df-a337-7e410c6ddf21"
	const userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36"
	registration := connect.NewRequest(&v1.RegisterRequest{Email: email, Password: password, BrowserId: browserID})
	registration.Header().Set("User-Agent", userAgent)
	registered, err := client.Register(ctx, registration)
	if err != nil {
		t.Fatal(err)
	}
	login := func(id string) string {
		t.Helper()
		request := connect.NewRequest(&v1.LoginRequest{Email: email, Password: password, BrowserId: id})
		request.Header().Set("User-Agent", userAgent)
		result, err := client.Login(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		return result.Msg.Token
	}
	other := login(otherID)
	current := login(browserID)
	for _, token := range []string{other, current} {
		listed, err := client.ListSessions(ctx, preferenceRequest(&v1.ListSessionsRequest{}, token))
		if err != nil || len(listed.Msg.Sessions) != 2 {
			t.Fatalf("list sessions: %v, %v", listed, err)
		}
		active := 0
		for _, session := range listed.Msg.Sessions {
			if session.ClientType != v1.SessionClientType_SESSION_CLIENT_TYPE_BROWSER || session.Browser != "Chrome" || session.Platform != "macos" || session.SignedInAt == 0 || session.ExpiresAt <= session.SignedInAt {
				t.Fatalf("session metadata: %v", session)
			}
			if session.Current {
				active++
			}
		}
		if active != 1 {
			t.Fatalf("current sessions for request: %d", active)
		}
	}
	if _, err := client.GetAccount(ctx, preferenceRequest(&v1.GetAccountRequest{}, registered.Msg.Token)); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("replaced token authentication: %v", err)
	}
}

func TestAccountSecurityConnect(t *testing.T) {
	ctx := t.Context()
	db, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var provider *httptest.Server
	provider = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer": provider.URL, "authorization_endpoint": provider.URL + "/authorize",
			"token_endpoint": provider.URL + "/token", "jwks_uri": provider.URL + "/keys",
		})
	}))
	t.Cleanup(provider.Close)
	cfg := config.Env{
		Registration: true, SessionTTL: time.Hour, Passkeys: true, SecretsConfigKey: testutil.SecretsConfigKey,
		OIDCProviders: "fixture|" + provider.URL + "|fixture|secret",
	}
	accounts := auth.Service{DB: db, Config: cfg}
	oidc, err := auth.NewOIDC(accounts, cfg)
	if err != nil {
		t.Fatal(err)
	}
	box, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	keys, err := auth.NewPasskeys(accounts, cfg, box)
	if err != nil {
		t.Fatal(err)
	}
	handler := (&Server{Auth: accounts, OIDC: oidc, Passkeys: keys}).Handler(cfg)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	localOrigin := strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	client := cloudv1connect.NewCloudServiceClient(server.Client(), localOrigin+"/api/rpc")
	const password = "test account password"
	registered, err := client.Register(ctx, connect.NewRequest(&v1.RegisterRequest{Email: "owner@example.test", Password: password}))
	if err != nil {
		t.Fatal(err)
	}
	token := registered.Msg.Token
	other, err := accounts.Issue(ctx, registered.Msg.Account.Id)
	if err != nil {
		t.Fatal(err)
	}

	methods, err := client.GetAuthMethods(ctx, connect.NewRequest(&v1.GetAuthMethodsRequest{}))
	if err != nil || !methods.Msg.PasskeysEnabled || methods.Msg.PasskeyOrigin != localOrigin {
		t.Fatalf("sign-in methods: %v, %v", methods, err)
	}
	ipClient := cloudv1connect.NewCloudServiceClient(server.Client(), server.URL+"/api/rpc")
	methods, err = ipClient.GetAuthMethods(ctx, connect.NewRequest(&v1.GetAuthMethodsRequest{}))
	if err != nil || methods.Msg.PasskeysEnabled || methods.Msg.PasskeyOrigin != "" || len(methods.Msg.Oidc) != 1 {
		t.Fatalf("sign-in methods on loopback IP: %v, %v", methods, err)
	}
	beginLogin, err := client.BeginPasskeyLogin(ctx, connect.NewRequest(&v1.BeginPasskeyLoginRequest{}))
	if err != nil || beginLogin.Msg.Id == "" || !json.Valid([]byte(beginLogin.Msg.OptionsJson)) ||
		beginLogin.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("anonymous passkey ceremony: %v, %v", beginLogin, err)
	}
	if _, err := client.BeginPasskeyRegistration(ctx, connect.NewRequest(&v1.BeginPasskeyRegistrationRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("anonymous passkey registration: %v", err)
	}

	linkReq := preferenceRequest(&v1.BeginOIDCLinkRequest{Provider: "fixture"}, token)
	if _, err := client.BeginOIDCLink(ctx, linkReq); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("link without reauthentication: %v", err)
	}
	if _, err := client.VerifySecurityPassword(ctx, preferenceRequest(&v1.VerifySecurityPasswordRequest{Password: password}, token)); err != nil {
		t.Fatal(err)
	}
	status, err := client.GetAccountSecurity(ctx, preferenceRequest(&v1.GetAccountSecurityRequest{}, token))
	if err != nil || !status.Msg.RecentlyVerified || !status.Msg.HasPassword || !status.Msg.AllowChanges ||
		len(status.Msg.OidcProviders) != 1 || status.Msg.EmailChangeEnabled {
		t.Fatalf("security status: %v, %v", status, err)
	}
	status, err = client.GetAccountSecurity(ctx, preferenceRequest(&v1.GetAccountSecurityRequest{}, other))
	if err != nil || status.Msg.RecentlyVerified {
		t.Fatalf("verification leaked to another session: %v, %v", status, err)
	}
	sessions, err := client.ListSessions(ctx, preferenceRequest(&v1.ListSessionsRequest{}, token))
	if err != nil || len(sessions.Msg.Sessions) != 2 {
		t.Fatalf("session list: %v, %v", sessions, err)
	}
	otherSessions, err := client.ListSessions(ctx, preferenceRequest(&v1.ListSessionsRequest{}, other))
	if err != nil || len(otherSessions.Msg.Sessions) != len(sessions.Msg.Sessions) {
		t.Fatalf("second session list: %v, %v", otherSessions, err)
	}
	for i, row := range sessions.Msg.Sessions {
		if row.Id != otherSessions.Msg.Sessions[i].Id || row.Current == otherSessions.Msg.Sessions[i].Current {
			t.Fatalf("current session is not request-relative: %v, %v", sessions.Msg.Sessions, otherSessions.Msg.Sessions)
		}
	}

	link, err := client.BeginOIDCLink(ctx, linkReq)
	if err != nil {
		t.Fatal(err)
	}
	target, err := url.Parse(link.Msg.AuthorizationUrl)
	if err != nil || target.Scheme+"://"+target.Host != provider.URL {
		t.Fatalf("OIDC authorization destination: %v, %v", target, err)
	}
	if got := target.Query().Get("redirect_uri"); got != localOrigin+"/api/oidc/fixture/callback" {
		t.Fatalf("OIDC callback: %q", got)
	}
	headers := http.Response{Header: link.Header()}
	cookies := headers.Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].Secure || cookies[0].Path != "/api/oidc/" ||
		cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].Value != target.Query().Get("state") {
		t.Fatalf("OIDC browser state not set by Connect: %v", cookies)
	}

	const proxyHost = "clara.example.test:8443"
	proxied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = proxyHost
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-Host", "other.example.test")
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(proxied.Close)
	proxyClient := cloudv1connect.NewCloudServiceClient(proxied.Client(), proxied.URL+"/api/rpc")
	methods, err = proxyClient.GetAuthMethods(ctx, connect.NewRequest(&v1.GetAuthMethodsRequest{}))
	if err != nil || !methods.Msg.PasskeysEnabled || methods.Msg.PasskeyOrigin != "https://"+proxyHost {
		t.Fatalf("sign-in methods via TLS proxy: %v, %v", methods, err)
	}
	link, err = proxyClient.BeginOIDCLink(ctx, preferenceRequest(&v1.BeginOIDCLinkRequest{Provider: "fixture"}, token))
	if err != nil {
		t.Fatal(err)
	}
	target, err = url.Parse(link.Msg.AuthorizationUrl)
	if err != nil || target.Query().Get("redirect_uri") != "https://"+proxyHost+"/api/oidc/fixture/callback" {
		t.Fatalf("OIDC callback via TLS proxy: %v, %v", target, err)
	}
	headers = http.Response{Header: link.Header()}
	cookies = headers.Cookies()
	if len(cookies) != 1 || !cookies[0].Secure {
		t.Fatalf("OIDC browser state via TLS proxy: %v", cookies)
	}
}
