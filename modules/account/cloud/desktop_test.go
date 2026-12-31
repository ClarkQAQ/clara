package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/postgresfixture"
)

const (
	testDesktopRedirect  = "http://127.0.0.1:49234/oauth/callback"
	testDesktopVerifier  = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	testDesktopChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
)

func TestDesktopAuthorization(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		testDesktopAuthorization(t, "")
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		testDesktopAuthorization(t, postgresfixture.DSN(t))
	})
}

func testDesktopAuthorization(t *testing.T, databaseURL string) {
	t.Helper()
	ctx := t.Context()
	db, err := store.Initialize(ctx, store.Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	service := Service{DB: db}
	if err := testutil.Account(ctx, db, "desktop-user", "desktop@example.test"); err != nil {
		t.Fatal(err)
	}
	browser, err := service.Issue(ctx, "desktop-user")
	if err != nil {
		t.Fatal(err)
	}
	browserHeader := "Bearer " + browser
	if _, err := service.DesktopSession(ctx, browserHeader); !errors.Is(err, ErrCredentials) {
		t.Fatalf("browser token accepted as a desktop token: %v", err)
	}
	if _, err := service.RevokeDesktop(ctx, browserHeader); !errors.Is(err, ErrCredentials) {
		t.Fatalf("browser token accepted by desktop logout: %v", err)
	}
	if _, err := service.AuthorizeDesktop(ctx, "", testDesktopRedirect, testDesktopChallenge); !errors.Is(err, ErrCredentials) {
		t.Fatalf("authorization without a browser session: %v", err)
	}
	delegated, err := service.Issue(ctx, "desktop-user")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Session.UpdateOneID(digest(delegated)).SetOriginID("delegated").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AuthorizeDesktop(ctx, "Bearer "+delegated, testDesktopRedirect, testDesktopChallenge); !errors.Is(err, ErrCredentials) {
		t.Fatalf("authorization with a delegated session: %v", err)
	}
	for _, redirect := range []string{
		"https://127.0.0.1:49234/oauth/callback",
		"http://localhost:49234/oauth/callback",
		"http://example.test:49234/oauth/callback",
		"http://127.0.0.1/oauth/callback",
		"http://127.0.0.1:0/oauth/callback",
		"http://127.0.0.1:49234/%6fauth/callback",
		"http://127.0.0.1:49234/oauth/callback?extra=1",
	} {
		if _, err := service.AuthorizeDesktop(ctx, browserHeader, redirect, testDesktopChallenge); !errors.Is(err, ErrDesktopLoginRequest) {
			t.Fatalf("accepted invalid redirect %q: %v", redirect, err)
		}
	}
	if _, err := service.AuthorizeDesktop(ctx, browserHeader, testDesktopRedirect, testDesktopChallenge+"="); !errors.Is(err, ErrDesktopLoginRequest) {
		t.Fatalf("accepted padded challenge: %v", err)
	}
	authorize := func() string {
		t.Helper()
		code, err := service.AuthorizeDesktop(ctx, browserHeader, testDesktopRedirect, testDesktopChallenge)
		if err != nil {
			t.Fatal(err)
		}
		return code
	}
	code := authorize()
	device := SessionClient{ID: testDesktopChallenge, Platform: "darwin", DeviceName: "Desk Mac"}
	for _, id := range []string{"", "invalid"} {
		if _, err := service.ExchangeDesktopCode(ctx, testDesktopRedirect, code, testDesktopVerifier, SessionClient{ID: id}); !errors.Is(err, ErrDesktopLoginRequest) {
			t.Fatalf("accepted invalid device ID %q: %v", id, err)
		}
	}
	if _, err := service.ExchangeDesktopCode(ctx, testDesktopRedirect, code, strings.Repeat("x", 43), device); !errors.Is(err, ErrCredentials) {
		t.Fatalf("accepted another verifier: %v", err)
	}
	if _, err := service.ExchangeDesktopCode(ctx, "http://127.0.0.1:49235/oauth/callback", code, testDesktopVerifier, device); !errors.Is(err, ErrCredentials) {
		t.Fatalf("accepted another redirect: %v", err)
	}
	type exchangeResult struct {
		token string
		err   error
	}
	results := make(chan exchangeResult, 2)
	for range 2 {
		go func() {
			token, err := service.ExchangeDesktopCode(ctx, testDesktopRedirect, code, testDesktopVerifier, device)
			results <- exchangeResult{token, err}
		}()
	}
	var token string
	var rejected int
	for range 2 {
		result := <-results
		switch {
		case result.err == nil && result.token != "":
			token = result.token
		case errors.Is(result.err, ErrCredentials):
			rejected++
		default:
			t.Fatalf("unexpected exchange result: %v", result.err)
		}
	}
	if rejected != 1 || token == "" || token == browser {
		t.Fatal("concurrent exchange did not create exactly one independent desktop session")
	}
	if err := service.PruneCredentials(ctx, time.Now().AddDate(1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	header := "Bearer " + token
	if value, err := service.DesktopSession(ctx, header); err != nil || value.AccountID != "desktop-user" || value.ClientID != device.ID ||
		value.ID != digest(token) || value.Platform != "macos" || value.DeviceName != device.DeviceName {
		t.Fatalf("desktop authentication = %v, %v", value, err)
	}
	if _, err := service.AuthenticateSession(ctx, header); !errors.Is(err, ErrCredentials) {
		t.Fatalf("desktop token accepted as an ordinary session: %v", err)
	}
	if _, err := service.Authenticate(ctx, header); !errors.Is(err, ErrCredentials) {
		t.Fatalf("desktop token accepted for account access: %v", err)
	}
	if _, err := service.LiveActor(ctx, header, "desktop-user"); !errors.Is(err, ErrCredentials) {
		t.Fatalf("desktop token accepted for live account access: %v", err)
	}
	if err := service.Revoke(ctx, header); !errors.Is(err, ErrCredentials) {
		t.Fatalf("desktop token accepted by browser logout: %v", err)
	}
	if _, err := service.AuthorizeDesktop(ctx, header, testDesktopRedirect, testDesktopChallenge); !errors.Is(err, ErrCredentials) {
		t.Fatalf("desktop token can issue another desktop login code: %v", err)
	}
	replacement, err := service.ExchangeDesktopCode(ctx, testDesktopRedirect, authorize(), testDesktopVerifier, device)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.DesktopSession(ctx, header); !errors.Is(err, ErrCredentials) {
		t.Fatalf("replaced desktop token accepted: %v", err)
	}
	sessions, err := service.Sessions(ctx, "desktop-user", browserHeader)
	if err != nil || len(sessions) != 3 {
		t.Fatalf("session list after desktop replacement = %+v, %v", sessions, err)
	}
	for _, item := range sessions {
		if item.Desktop != (item.ID == digest(replacement)) || item.Current != (item.ID == digest(browser)) ||
			(item.Desktop && (item.Platform != "macos" || item.DeviceName != "Desk Mac")) {
			t.Fatalf("unexpected session after desktop replacement: %+v", item)
		}
	}
	header = "Bearer " + replacement
	if account, err := service.RevokeDesktop(ctx, header); err != nil || account != "desktop-user" {
		t.Fatalf("revoked account = %q, %v", account, err)
	}
	if _, err := service.DesktopSession(ctx, header); !errors.Is(err, ErrCredentials) {
		t.Fatalf("revoked desktop token accepted: %v", err)
	}

	expired := authorize()
	if err := db.DesktopLoginCode.UpdateOneID(digest(expired)).SetExpiresAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ExchangeDesktopCode(ctx, testDesktopRedirect, expired, testDesktopVerifier, device); !errors.Is(err, ErrCredentials) {
		t.Fatalf("expired code accepted: %v", err)
	}
	pending := authorize()
	if err := service.Revoke(ctx, browserHeader); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ExchangeDesktopCode(ctx, testDesktopRedirect, pending, testDesktopVerifier, device); !errors.Is(err, ErrCredentials) {
		t.Fatalf("code from revoked browser session accepted: %v", err)
	}
}
