package auth

import (
	"errors"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/db/entstore"
	"clara/internal/secret"
	"clara/internal/testutil"
	"clara/internal/testutil/postgresfixture"
)

func TestDeviceTrustAndAllSignOut(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testDeviceTrustAndAllSignOut(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { testDeviceTrustAndAllSignOut(t, postgresfixture.DSN(t)) })
}

func testDeviceTrustAndAllSignOut(t *testing.T, dsn string) {
	t.Helper()
	ctx := t.Context()
	store, err := entstore.Initialize(ctx, entstore.Config{DataRoot: t.TempDir(), DatabaseURL: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	service := Service{DB: store, Config: config.Env{Registration: true, SessionTTL: time.Hour, SecretsConfigKey: testutil.SecretsConfigKey}}
	const password = "fixture account password"
	owner, err := service.Register(ctx, "owner@example.test", password)
	if err != nil {
		t.Fatal(err)
	}
	other, err := service.Register(ctx, "other@example.test", password)
	if err != nil {
		t.Fatal(err)
	}
	browser := BrowserSessionClient(testBrowserID, "Mozilla/5.0 (Macintosh) Chrome/140.0.0.0 Safari/537.36")
	issue := func(account string, client SessionClient) string {
		t.Helper()
		token, err := service.Issue(ctx, account, client)
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + token
	}
	current := issue(owner.ID, browser)
	remote := issue(owner.ID, SessionClient{})
	unrelated := issue(other.ID, browser)
	if err := service.TrustCurrentDevice(ctx, remote, "123456"); !errors.Is(err, ErrDeviceTrustUnavailable) {
		t.Fatalf("a session without a device identifier can be trusted: %v", err)
	}
	const authenticatorID = "fixture-authenticator"
	seed := []byte("a twenty byte secret")
	box, err := secret.New(testutil.SecretsConfigKey)
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := box.SealText(authenticatorScope(owner.ID, authenticatorID), mfaEncoding.EncodeToString(seed))
	if err != nil {
		t.Fatal(err)
	}
	codes, digests, err := newRecoveryCodes()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AccountMFA.Create().SetID(authenticatorID).SetAccountID(owner.ID).SetCiphertext(ciphertext).
		SetRecoveryDigests(digests).SetLastStep(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	code := authenticatorCode(seed, time.Now().Unix()/authenticatorPeriod)
	if err := service.TrustCurrentDevice(ctx, current, code); err != nil {
		t.Fatal(err)
	}
	_, devices, err := service.SessionOverview(ctx, owner.ID, current)
	if err != nil || len(devices) != 1 || devices[0].Browser != "Chrome" {
		t.Fatalf("trusted devices: %v, %v", devices, err)
	}
	deviceID := devices[0].ID
	if err := service.RemoveTrustedDevice(ctx, unrelated, deviceID); err != nil {
		t.Fatal(err)
	}
	if err := service.Revoke(ctx, current); err != nil {
		t.Fatal(err)
	}
	rows, devices, err := service.SessionOverview(ctx, owner.ID, remote)
	if err != nil || len(rows) != 1 || rows[0].TrustedDeviceID != "" || len(devices) != 1 || devices[0].ID != deviceID {
		t.Fatalf("offline trusted device: %v, %v, %v", rows, devices, err)
	}
	verified, err := service.Login(ctx, owner.Email, password)
	if err != nil {
		t.Fatal(err)
	}
	login, err := service.IssuePasswordSession(ctx, verified, browser)
	if err != nil || login.Token != "" || login.Challenge == "" {
		t.Fatalf("a trusted device replaced MFA: %+v, %v", login, err)
	}
	updated, token, err := service.CompleteMFALogin(ctx, login.Challenge, codes[0])
	if err != nil || updated.ID != owner.ID || token == "" {
		t.Fatalf("complete sign-in: %v", err)
	}
	current = "Bearer " + token
	rows, _, err = service.SessionOverview(ctx, owner.ID, current)
	if err != nil || len(rows) != 2 {
		t.Fatalf("active sessions: %v, %v", rows, err)
	}
	for _, row := range rows {
		if row.Current && (row.TrustedDeviceID != deviceID || row.CanTrust) {
			t.Fatalf("device trust lost during sign-in: %+v", row)
		}
	}
	if err := service.RevokeSignInSession(ctx, remote, digest(token)); err != nil {
		t.Fatal(err)
	}
	_, devices, err = service.SessionOverview(ctx, owner.ID, remote)
	if err != nil || len(devices) != 0 {
		t.Fatalf("remote sign-out retained trust: %v, %v", devices, err)
	}
	login, err = service.IssuePasswordSession(ctx, verified, browser)
	if err != nil || login.Challenge == "" {
		t.Fatalf("start another sign-in: %v", err)
	}
	if _, err := service.AuthenticateSession(ctx, remote); err != nil {
		t.Fatal(err)
	}
	if err := service.RevokeAllSessions(ctx, remote); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AuthenticateSession(ctx, remote); !errors.Is(err, ErrCredentials) {
		t.Fatalf("current cached session survived sign-out: %v", err)
	}
	if _, err := service.AuthenticateSession(ctx, unrelated); err != nil {
		t.Fatalf("sign-out affected another account: %v", err)
	}
	if _, _, err := service.CompleteMFALogin(ctx, login.Challenge, codes[1]); !errors.Is(err, ErrMFAChallenge) {
		t.Fatalf("pending login survived sign-out: %v", err)
	}
}
