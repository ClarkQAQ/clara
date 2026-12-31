package server

import (
	"net/http/httptest"
	"testing"
	"time"

	"clara/internal/config"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/selected/account/cloud"
	"clara/internal/testutil"
	"connectrpc.com/connect"
)

func TestSecurityHistoryPagesAndSessionRevocation(t *testing.T) {
	ctx := t.Context()
	db, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cfg := config.Env{Registration: true, SecretsConfigKey: testutil.SecretsConfigKey}
	app := &Server{Context: Context{Auth: auth.Service{DB: db, Config: cfg}}}
	site := httptest.NewServer(app.Handler(cfg))
	t.Cleanup(site.Close)
	client := cloudv1connect.NewCloudServiceClient(site.Client(), site.URL+"/api/rpc")
	const email = "history@example.test"
	const password = "the fixture password"
	const userAgent = "Mozilla/5.0 (iPhone) Version/18.0 Mobile Safari/605.1.15"
	if _, err := client.ListSecurityHistory(ctx, connect.NewRequest(&v1.ListSecurityHistoryRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("anonymous history: %v", err)
	}
	registration := connect.NewRequest(&v1.RegisterRequest{Email: email, Password: password, BrowserId: "bd82580a-96fb-48ac-aab3-078bc1b089e9"})
	registration.Header().Set("User-Agent", userAgent)
	owner, err := client.Register(ctx, registration)
	if err != nil {
		t.Fatal(err)
	}
	other, err := client.Register(ctx, connect.NewRequest(&v1.RegisterRequest{Email: "private@example.test", Password: password}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ChangePassword(ctx, preferenceRequest(&v1.ChangePasswordRequest{OldPassword: password, NewPassword: "updated fixture password"}, owner.Msg.Token)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.RevokeAllSessions(ctx, preferenceRequest(&v1.RevokeAllSessionsRequest{}, owner.Msg.Token)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListSessions(ctx, preferenceRequest(&v1.ListSessionsRequest{}, owner.Msg.Token)); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("revoked history session: %v", err)
	}
	login, err := client.Login(ctx, connect.NewRequest(&v1.LoginRequest{Email: email, Password: "updated fixture password"}))
	if err != nil {
		t.Fatal(err)
	}
	// Give all events the same timestamp to exercise the cursor tie-breaker.
	if err := db.AuditEntry.Update().SetCreatedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	var cursor string
	var previous int64
	for _, action := range []string{"account.login", "account.session.revoke_all", "account.password.change", "account.login"} {
		page, err := client.ListSecurityHistory(ctx, preferenceRequest(&v1.ListSecurityHistoryRequest{Limit: 1, Cursor: cursor}, login.Msg.Token))
		if err != nil || len(page.Msg.Events) != 1 || page.Msg.Events[0].Action != action {
			t.Fatalf("history page for %s: %v, %v", action, page, err)
		}
		event := page.Msg.Events[0]
		if previous != 0 && (event.Id >= previous || event.Browser != "Safari" || event.Platform != "ios" || event.DeviceName != "iPhone") {
			t.Fatalf("history device or pagination: %+v", event)
		}
		previous, cursor = event.Id, page.Msg.NextCursor
	}
	if cursor != "" {
		t.Fatal("unexpected continuation after final history row")
	}
	page, err := client.ListSecurityHistory(ctx, preferenceRequest(&v1.ListSecurityHistoryRequest{}, other.Msg.Token))
	if err != nil || len(page.Msg.Events) != 1 || page.Msg.Events[0].Action != "account.login" || page.Msg.Events[0].Browser == "Safari" {
		t.Fatalf("another account's history: %v, %v", page, err)
	}
}
