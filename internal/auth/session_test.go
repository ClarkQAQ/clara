package auth

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/audit"
	"clara/internal/config"
	"clara/internal/db/entstore"
	"clara/internal/testutil"
	"clara/internal/testutil/postgresfixture"
)

const testBrowserID = "d7099ef1-3269-429b-b3f4-d703fe51dd43"

func TestBrowserSessionClient(t *testing.T) {
	tests := []struct {
		agent, browser, platform, device string
	}{
		{"Mozilla/5.0 (Macintosh) Chrome/130.0 Safari/537.36 Edg/130.0", "Edge", "macos", ""},
		{"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) FxiOS/135.0 Safari/605.1.15", "Firefox", "ios", "iPhone"},
		{"Mozilla/5.0 (iPad; CPU OS 18_1 like Mac OS X) Version/18.1 Safari/605.1.15", "Safari", "ipados", "iPad"},
		{"Mozilla/5.0 (Linux; Android 13) Chrome/130.0 Mobile Safari/537.36", "Chrome", "android", ""},
		{"", "", "", ""},
	}
	for _, test := range tests {
		got := BrowserSessionClient(strings.ToUpper(testBrowserID), test.agent)
		want := SessionClient{ID: testBrowserID, Browser: test.browser, Platform: test.platform, DeviceName: test.device}
		if got != want {
			t.Errorf("client for %q = %+v, want %+v", test.agent, got, want)
		}
	}
	if got := BrowserSessionClient("{"+testBrowserID+"}", ""); got.ID != "" {
		t.Errorf("accepted noncanonical browser ID %q", got.ID)
	}
}

func TestBrowserSessionReplacement(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testBrowserSessionReplacement(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { testBrowserSessionReplacement(t, postgresfixture.DSN(t)) })
}

func testBrowserSessionReplacement(t *testing.T, databaseURL string) {
	t.Helper()
	ctx := t.Context()
	store, err := entstore.Initialize(ctx, entstore.Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	service := Service{DB: store, Config: config.Env{Registration: true, SessionTTL: time.Hour, SecretsConfigKey: testutil.SecretsConfigKey}}
	const password = "a browser password"
	first, err := service.Register(ctx, "browser@example.test", password)
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.Register(ctx, "another@example.test", password)
	if err != nil {
		t.Fatal(err)
	}
	client := BrowserSessionClient(testBrowserID, "Mozilla/5.0 (Windows NT 10.0) Firefox/145.0")
	otherClient := BrowserSessionClient("8ca92d6d-6bd2-4f77-87d7-a450e32a09d5", "")
	issue := func(accountID string, client SessionClient) string {
		t.Helper()
		token, err := service.Issue(ctx, accountID, client)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := service.AuthenticateSession(ctx, "Bearer "+token); err != nil {
			t.Fatal(err)
		}
		return token
	}
	previous := issue(first.ID, client)
	independent := issue(first.ID, otherClient)
	otherAccount := issue(second.ID, client)
	code, err := service.AuthorizeDesktop(ctx, "Bearer "+previous, testDesktopRedirect, testDesktopChallenge)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := service.Login(ctx, first.Email, password)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		token string
		err   error
	}
	results := make(chan result, 4)
	for range cap(results) {
		go func() {
			signedIn, err := service.IssuePasswordSession(ctx, verified, client)
			results <- result{signedIn.Token, err}
		}()
	}
	var issued []string
	for range cap(results) {
		got := <-results
		if got.err != nil {
			t.Fatal(got.err)
		}
		issued = append(issued, got.token)
	}
	var active []string
	for _, token := range append(issued, previous) {
		if _, err := service.AuthenticateSession(ctx, "Bearer "+token); err == nil {
			active = append(active, token)
		} else if !errors.Is(err, ErrCredentials) {
			t.Fatal(err)
		}
	}
	if len(active) != 1 || active[0] == previous {
		t.Fatal("repeated sign-in must replace the cached session and leave exactly one active token")
	}
	if _, err := service.ExchangeDesktopCode(ctx, testDesktopRedirect, code, testDesktopVerifier); !errors.Is(err, ErrCredentials) {
		t.Fatalf("desktop code from replaced browser session = %v", err)
	}
	rows, err := service.Sessions(ctx, first.ID, "Bearer "+active[0])
	if err != nil || len(rows) != 2 {
		t.Fatalf("active sessions = %+v, %v", rows, err)
	}
	for _, row := range rows {
		if !row.BrowserClient || row.SignedInAt <= 0 || row.Expires <= row.SignedInAt {
			t.Fatalf("invalid browser session metadata: %+v", row)
		}
		if row.Current != (row.ID == digest(active[0])) || (row.Current && (row.Browser != "Firefox" || row.Platform != "windows")) {
			t.Fatalf("unexpected current session: %+v", row)
		}
	}
	if err := service.RevokeSession(ctx, audit.Actor{Identity: first.ID}, digest(active[0])); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AuthenticateSession(ctx, "Bearer "+active[0]); !errors.Is(err, ErrCredentials) {
		t.Fatalf("revoke replaced session = %v", err)
	}
	var queries atomic.Int32
	store.Session.Intercept(countCacheQueries(&queries))
	for _, token := range []string{independent, otherAccount} {
		if _, err := service.AuthenticateSession(ctx, "Bearer "+token); err != nil {
			t.Fatalf("session on another client or account did not remain active: %v", err)
		}
	}
	if queries.Load() != 0 {
		t.Fatal("replacement evicted another client's cached session")
	}
}
