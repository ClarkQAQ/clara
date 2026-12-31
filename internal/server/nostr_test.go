package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/apperror"
	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/account/cloud/authzen"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/testutil"
	"connectrpc.com/connect"
	"fiatjaf.com/nostr"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestNostrLoginAndDerivedSessionAdmission(t *testing.T) {
	ctx := t.Context()
	db, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	settings, err := runtimesettings.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	var response atomic.Int32
	var calls atomic.Int32
	pdp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch response.Load() {
		case 0:
			_, _ = w.Write([]byte(`{"decision":true}`))
		case 1:
			_, _ = w.Write([]byte(`{"decision":false}`))
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	t.Cleanup(pdp.Close)
	cfg := config.Env{
		Nostr:                     true,
		SecretsConfigKey:          testutil.SecretsConfigKey,
		NostrAuthZENEvaluationURL: pdp.URL + "/access/v1/evaluation",
		NostrAuthZENToken:         "test-token",
		NostrAuthZENCacheTTL:      10 * time.Minute,
	}
	admission, err := authzen.New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admission.Close)
	app := &Server{Context: Context{Auth: auth.Service{DB: db, Config: cfg, Settings: settings, AuthZEN: admission}}}
	selectPolicy := func(requirement runtimesettings.NostrAdmission) {
		t.Helper()
		_, err := settings.Update(ctx, audit.Actor{Identity: "test"}, settings.Current().Revision, func(next *runtimesettings.Values) error {
			next.Account.NostrAdmission = requirement
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	selectPolicy(runtimesettings.NostrAdmissionCustodied)
	server := httptest.NewServer(app.Handler(cfg))
	t.Cleanup(server.Close)
	client := cloudv1connect.NewCloudServiceClient(server.Client(), server.URL+"/api/rpc")
	methods, err := client.GetAuthMethods(ctx, connect.NewRequest(&v1.GetAuthMethodsRequest{}))
	if err != nil || !methods.Msg.NostrEnabled {
		t.Fatalf("GetAuthMethods = %v, %v", methods, err)
	}

	const url = "https://cloud.example/api/nostr/login?source=web"
	const body = `{"timezone":"Asia/Shanghai"}`
	key := nostr.Generate()
	sendLogin := func(header string, wantStatus int, wantReason string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/nostr/login?source=web", strings.NewReader(body))
		request.Host = "cloud.example"
		request.Header.Set("X-Forwarded-Proto", "https")
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", header)
		result := httptest.NewRecorder()
		app.Handler(cfg).ServeHTTP(result, request)
		if result.Code != wantStatus || result.Header().Get(apperror.HTTPCodeHeader) != wantReason || result.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("login status = %d, headers = %v, body = %s", result.Code, result.Header(), result.Body)
		}
		return result
	}
	response.Store(2)
	sendLogin(nostrTestHeader(t, key, url, body), http.StatusServiceUnavailable, "nostr_admission_unavailable")
	response.Store(1)
	sendLogin(nostrTestHeader(t, key, url, body), http.StatusForbidden, "nostr_admission_denied")
	if exists, err := db.Account.Query().Exist(ctx); err != nil || exists {
		t.Fatalf("failed admission created an account: %v, %v", exists, err)
	}
	response.Store(0)
	selectPolicy(runtimesettings.NostrAdmissionPhoneVerified)
	header := nostrTestHeader(t, key, url, body)
	result := sendLogin(header, http.StatusOK, "")
	var login v1.LoginResponse
	if err := protojson.Unmarshal(result.Body.Bytes(), &login); err != nil || login.Token == "" || !login.Account.GetAdmin() || login.Account.GetEmail() != "" || login.Account.GetNostrPubkey() == "" {
		t.Fatalf("invalid Nostr login response: %s, %v", result.Body, err)
	}
	sendLogin(header, http.StatusUnauthorized, "nostr_event_replayed")
	if calls.Load() != 3 {
		t.Fatalf("gateway requests after replay = %d", calls.Load())
	}
	if _, err := client.GetAccount(ctx, preferenceRequest(&v1.GetAccountRequest{}, login.Token)); err != nil {
		t.Fatal(err)
	}
	passwordAccount, err := app.Auth.Register(ctx, "another@example.test", "some test password")
	if err != nil {
		t.Fatal(err)
	}
	passwordToken, err := app.Auth.Issue(ctx, passwordAccount.ID)
	if err != nil {
		t.Fatal(err)
	}
	browser := "Bearer " + login.Token
	grant, _, err := app.Auth.Grant(ctx, browser, passwordAccount.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, delegated, err := app.Auth.Redeem(ctx, grant)
	if err != nil {
		t.Fatal(err)
	}
	const redirect = "http://127.0.0.1:49701/oauth/callback"
	const challenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	const verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	code, err := app.Auth.AuthorizeDesktop(ctx, browser, redirect, challenge)
	if err != nil {
		t.Fatal(err)
	}
	desktop, err := app.Auth.ExchangeDesktopCode(ctx, redirect, code, verifier, auth.SessionClient{ID: challenge})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("gateway requests with valid cache = %d", calls.Load())
	}
	streamCtx, cancelStream := context.WithTimeout(ctx, 20*time.Second)
	defer cancelStream()
	stream, err := client.WatchRequestLogs(streamCtx, preferenceRequest(&v1.WatchRequestLogsRequest{}, login.Token))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() {
		t.Fatalf("watch did not start: %v", stream.Err())
	}
	response.Store(1)
	selectPolicy(runtimesettings.NostrAdmissionCustodied)
	for _, token := range []string{login.Token, delegated} {
		if _, err := client.GetAccount(ctx, preferenceRequest(&v1.GetAccountRequest{}, token)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("Nostr-sourced request should be denied, got %v", err)
		}
	}
	if _, err := app.Auth.DesktopSession(ctx, "Bearer "+desktop); !errors.Is(err, authzen.ErrDenied) {
		t.Fatalf("desktop request should be denied, got %v", err)
	}
	if _, err := client.GetAccount(ctx, preferenceRequest(&v1.GetAccountRequest{}, passwordToken)); err != nil {
		t.Fatalf("password session should still work: %v", err)
	}
	if stream.Receive() || connect.CodeOf(stream.Err()) != connect.CodePermissionDenied {
		t.Fatalf("active Nostr watch should close on the next heartbeat, got %v", stream.Err())
	}
	selectPolicy(runtimesettings.NostrAdmissionOff)
	if _, err := client.GetAccount(ctx, preferenceRequest(&v1.GetAccountRequest{}, login.Token)); err != nil {
		t.Fatalf("session should recover after admission is disabled: %v", err)
	}
}

func nostrTestHeader(t *testing.T, key nostr.SecretKey, url, body string) string {
	t.Helper()
	payload := sha256.Sum256([]byte(body))
	event := nostr.Event{
		CreatedAt: nostr.Timestamp(time.Now().Unix()), Kind: nostr.KindHTTPAuth,
		Tags: nostr.Tags{{"u", url}, {"method", http.MethodPost}, {"payload", hex.EncodeToString(payload[:])}, {"nonce", nostr.Generate().Hex()}},
	}
	if err := event.Sign(key); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	return "Nostr " + base64.StdEncoding.EncodeToString(raw)
}
