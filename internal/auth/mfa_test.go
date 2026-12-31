package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"clara/ent/cloud/accountmfa"
	"clara/ent/cloud/mfachallenge"
	"clara/internal/secret"
	"fiatjaf.com/nostr"
)

func TestAuthenticatorCode(t *testing.T) {
	for _, fixture := range []struct {
		unix int64
		code string
	}{
		{59, "287082"}, {1111111109, "081804"}, {1111111111, "050471"},
		{1234567890, "005924"}, {2000000000, "279037"}, {20000000000, "353130"},
	} {
		key := []byte("12345678901234567890")
		now := time.Unix(fixture.unix, 0)
		step := fixture.unix / authenticatorPeriod
		if code := authenticatorCode(key, step); code != fixture.code {
			t.Errorf("code at %d = %s, want %s", fixture.unix, code, fixture.code)
		}
		seed := mfaEncoding.EncodeToString(key)
		for _, skew := range []int64{-1, 0, 1} {
			code := authenticatorCode(key, step+skew)
			if got, ok := verifyAuthenticatorStep(seed, code, now, -1); !ok || got != step+skew {
				t.Errorf("code at %d with skew %d = %d, %v", step, skew, got, ok)
			}
		}
		if _, ok := verifyAuthenticatorStep(seed, fixture.code, now, step); ok {
			t.Error("accepted a consumed step")
		}
	}
}

func TestAuthenticatorLifecycle(t *testing.T) {
	testOIDCBackends(t, func(t *testing.T, databaseURL string) {
		ctx := t.Context()
		service := nostrTestService(t, databaseURL)
		const email = "mfa@example.test"
		accountID, bearer := newOIDCTestAccount(t, service, email)
		legacy, err := service.Issue(ctx, accountID)
		if err != nil {
			t.Fatal(err)
		}
		legacy = "Bearer " + legacy
		preSetupCode, err := service.AuthorizeDesktop(ctx, legacy, testDesktopRedirect, testDesktopChallenge)
		if err != nil {
			t.Fatal(err)
		}
		device, err := service.StartDeviceGrant(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := service.DecideDeviceGrant(ctx, legacy, device.UserCode, true); err != nil {
			t.Fatal(err)
		}
		if _, err := service.BeginAuthenticatorSetup(ctx, bearer); !errors.Is(err, ErrSecurityVerification) {
			t.Fatalf("setup without recent verification: %v", err)
		}
		for _, header := range []string{bearer, legacy} {
			if err := service.VerifySecurityPassword(ctx, header, oidcFixturePassword); err != nil {
				t.Fatal(err)
			}
		}
		setup, err := service.BeginAuthenticatorSetup(ctx, bearer)
		if err != nil {
			t.Fatal(err)
		}
		uri, err := url.Parse(setup.ProvisioningURI)
		if err != nil || uri.Scheme != "otpauth" || uri.Path != "/Clara:"+email || uri.Query().Get("secret") != setup.Secret {
			t.Fatal("invalid authenticator provisioning URI")
		}
		if _, err := service.ConfirmAuthenticatorSetup(ctx, legacy, setup.ID, "invalid"); !errors.Is(err, ErrMFAChallenge) {
			t.Fatalf("setup challenge used from another session: %v", err)
		}
		if _, err := service.ConfirmAuthenticatorSetup(ctx, bearer, setup.ID, "invalid"); !errors.Is(err, ErrMFACode) {
			t.Fatalf("invalid setup code: %v", err)
		}
		step := time.Now().Unix() / authenticatorPeriod
		codes, err := service.ConfirmAuthenticatorSetup(ctx, bearer, setup.ID, fixtureAuthenticatorCode(t, setup.Secret, step))
		if err != nil || len(codes) != recoveryCodeCount {
			t.Fatalf("setup recovery code count = %d, %v", len(codes), err)
		}
		stored, err := currentAuthenticator(ctx, service.DB.Client, accountID)
		if err != nil || stored == nil || len(stored.RecoveryDigests) != recoveryCodeCount || strings.Contains(string(stored.Ciphertext), setup.Secret) {
			t.Fatal("authenticator was not persisted as ciphertext and recovery digests")
		}
		if _, err := service.BeginAuthenticatorSetup(ctx, bearer); !errors.Is(err, ErrAuthenticatorEnabled) {
			t.Fatalf("second enrollment on the same account: %v", err)
		}
		if _, err := service.Issue(ctx, accountID); !errors.Is(err, ErrMFAReauthRequired) {
			t.Fatalf("initial session issuance bypassed enabled authenticator: %v", err)
		}
		if _, err := service.ConfirmAuthenticatorSetup(ctx, bearer, setup.ID, "invalid"); !errors.Is(err, ErrMFAChallenge) {
			t.Fatalf("used setup challenge was retained: %v", err)
		}
		if _, err := service.ExchangeDesktopCode(ctx, testDesktopRedirect, preSetupCode, testDesktopVerifier, SessionClient{ID: testDesktopChallenge}); !errors.Is(err, ErrCredentials) {
			t.Fatalf("Desktop code issued before authenticator enable was accepted: %v", err)
		}
		if _, err := service.AuthorizeDesktop(ctx, legacy, testDesktopRedirect, testDesktopChallenge); !errors.Is(err, ErrMFAReauthRequired) {
			t.Fatalf("old browser session authorized Desktop without verification: %v", err)
		}
		if _, err := service.ExchangeDeviceGrant(ctx, device.DeviceCode, SessionClient{ID: testDesktopChallenge}); !errors.Is(err, ErrDeviceExpired) {
			t.Fatalf("pre-MFA device grant: %v", err)
		}
		device, err = service.StartDeviceGrant(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := service.DecideDeviceGrant(ctx, legacy, device.UserCode, true); !errors.Is(err, ErrMFAReauthRequired) {
			t.Fatalf("device approval without verification: %v", err)
		}
		if err := service.VerifySessionAuthenticator(ctx, legacy, codes[0]); err != nil {
			t.Fatal(err)
		}
		if err := service.DecideDeviceGrant(ctx, legacy, device.UserCode, true); err != nil {
			t.Fatalf("device approval after verification: %v", err)
		}
		code, err := service.AuthorizeDesktop(ctx, legacy, testDesktopRedirect, testDesktopChallenge)
		if err != nil {
			t.Fatal(err)
		}
		if token, err := service.ExchangeDesktopCode(ctx, testDesktopRedirect, code, testDesktopVerifier, SessionClient{ID: testDesktopChallenge}); err != nil || token == "" {
			t.Fatalf("exchange after MFA verification: %v", err)
		}
		first := passwordMFAChallenge(t, service, email)
		second := passwordMFAChallenge(t, service, email)
		if _, err := service.Authenticate(ctx, "Bearer "+first); !errors.Is(err, ErrCredentials) {
			t.Fatalf("MFA challenge accepted as full session: %v", err)
		}
		replayed := fixtureAuthenticatorCode(t, setup.Secret, step)
		if _, _, err := service.CompleteMFALogin(ctx, first, replayed); !errors.Is(err, ErrMFACode) {
			t.Fatalf("setup code reused to sign in: %v", err)
		}
		nextCode := fixtureAuthenticatorCode(t, setup.Secret, step+1)
		results := make(chan error, 2)
		for _, candidate := range []string{first, second} {
			go func() {
				_, _, err := service.CompleteMFALogin(ctx, candidate, nextCode)
				results <- err
			}()
		}
		var success, replay int
		for range cap(results) {
			switch err := <-results; {
			case err == nil:
				success++
			case errors.Is(err, ErrMFACode):
				replay++
			default:
				t.Fatal(err)
			}
		}
		if success != 1 || replay != 1 {
			t.Fatalf("concurrent OTP results = %d success, %d replay", success, replay)
		}
		third := passwordMFAChallenge(t, service, email)
		if _, _, err := service.CompleteMFALogin(ctx, third, codes[0]); !errors.Is(err, ErrMFACode) {
			t.Fatalf("recovery code reused after Desktop verification: %v", err)
		}
		if account, token, err := service.CompleteMFALogin(ctx, third, codes[1]); err != nil || account.ID != accountID || token == "" {
			t.Fatalf("MFA login with recovery code: %v", err)
		}
		if _, _, err := service.CompleteMFALogin(ctx, third, codes[2]); !errors.Is(err, ErrMFAChallenge) {
			t.Fatalf("reused sign-in challenge: %v", err)
		}
		replacement, err := service.RegenerateAuthenticatorRecoveryCodes(ctx, bearer, codes[2])
		if err != nil || len(replacement) != recoveryCodeCount {
			t.Fatalf("regenerated recovery code count = %d, %v", len(replacement), err)
		}
		pending := passwordMFAChallenge(t, service, email)
		if _, _, err := service.CompleteMFALogin(ctx, pending, codes[3]); !errors.Is(err, ErrMFACode) {
			t.Fatalf("old recovery code remained valid after regeneration: %v", err)
		}
		if err := service.DisableAuthenticator(ctx, bearer, replacement[0]); err != nil {
			t.Fatal(err)
		}
		if _, _, err := service.CompleteMFALogin(ctx, pending, replacement[1]); !errors.Is(err, ErrMFAChallenge) {
			t.Fatalf("old login challenge remained valid after MFA disable: %v", err)
		}
		verified, err := service.Login(ctx, email, oidcFixturePassword)
		if err != nil {
			t.Fatal(err)
		}
		if result, err := service.IssuePasswordSession(ctx, verified); err != nil || result.Token == "" || result.Challenge != "" {
			t.Fatalf("password sign-in remained gated after MFA disable: %v", err)
		}
	})
}

func TestAuthenticatorLoginFactorsAndThrottle(t *testing.T) {
	ctx := t.Context()
	service := nostrTestService(t, "")
	service.Config.Passkeys = true
	const email = "mfa-factors@example.test"
	accountID, bearer := newOIDCTestAccount(t, service, email)
	if err := service.VerifySecurityPassword(ctx, bearer, oidcFixturePassword); err != nil {
		t.Fatal(err)
	}
	setup, err := service.BeginAuthenticatorSetup(ctx, bearer)
	if err != nil {
		t.Fatal(err)
	}
	code := fixtureAuthenticatorCode(t, setup.Secret, time.Now().Unix()/authenticatorPeriod)
	codes, err := service.ConfirmAuthenticatorSetup(ctx, bearer, setup.ID, code)
	if err != nil {
		t.Fatal(err)
	}
	pubkey := nostr.KeyOne.Public().Hex()
	account, err := service.DB.Account.UpdateOneID(accountID).SetNostrPubkey(pubkey).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.DB.OIDCIdentity.Create().SetAccountID(accountID).SetIssuer("issuer").SetSubject("mfa-subject").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	box, err := secret.New(service.Config.SecretsConfigKey)
	if err != nil {
		t.Fatal(err)
	}
	passkeys, err := NewPasskeys(service, service.Config, box)
	if err != nil {
		t.Fatal(err)
	}
	keys := passkeys.ForOrigin("https://clara.example.test")
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	device := testPasskey{public: public, private: private, id: []byte("authenticator-test-credential"), handle: passkeyUser{account: account}.WebAuthnID()}
	registration, err := keys.BeginRegistration(ctx, bearer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.FinishRegistration(ctx, bearer, registration.ID, "Key", device.registration(t, keys, registration)); err != nil {
		t.Fatal(err)
	}
	login, err := keys.BeginLogin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, passkeyResult, err := keys.FinishLogin(ctx, login.ID, device.assertion(t, keys, login, keys.Origin(), 1, true))
	if err != nil {
		t.Fatal(err)
	}
	_, oidcResult, err := service.oidcLogin(ctx, "issuer", oidcClaims{Subject: "mfa-subject"}, "")
	if err != nil {
		t.Fatal(err)
	}
	_, nostrResult, err := service.LoginNostr(ctx, pubkey, digest("test sign-in"), time.Now().Add(time.Minute).UnixMilli(), "")
	if err != nil {
		t.Fatal(err)
	}
	for i, result := range []SignInResult{passkeyResult, oidcResult, nostrResult} {
		if result.Challenge == "" || result.Token != "" {
			t.Errorf("factor %d signed in before MFA", i)
			continue
		}
		value, token, err := service.CompleteMFALogin(ctx, result.Challenge, codes[i])
		if err != nil || value.ID != accountID || token == "" {
			t.Errorf("factor %d failed MFA sign-in: %v", i, err)
		}
	}
	for range mfaAttemptLimit {
		challenge := passwordMFAChallenge(t, service, email)
		if _, _, err := service.CompleteMFALogin(ctx, challenge, "invalid"); !errors.Is(err, ErrMFACode) {
			t.Fatalf("invalid code before hitting limit: %v", err)
		}
	}
	challenge := passwordMFAChallenge(t, service, email)
	if _, _, err := service.CompleteMFALogin(ctx, challenge, codes[3]); !errors.Is(err, ErrMFAAttempts) {
		t.Fatalf("separate challenge avoided account OTP throttling: %v", err)
	}
	if _, err := service.DB.AccountMFA.Update().Where(accountmfa.AccountIDEQ(accountID)).SetRetryAt(0).Save(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.CompleteMFALogin(ctx, challenge, codes[3]); err != nil {
		t.Fatalf("sign-in after throttle period: %v", err)
	}
	challenge = passwordMFAChallenge(t, service, email)
	if err := service.DB.MFAChallenge.UpdateOneID(digest(challenge)).SetExpiresAt(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.CompleteMFALogin(ctx, challenge, codes[4]); !errors.Is(err, ErrMFAChallenge) {
		t.Fatalf("expired challenge was accepted: %v", err)
	}
	if err := service.PruneCredentials(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if exists, err := service.DB.MFAChallenge.Query().Where(mfachallenge.IDEQ(digest(challenge))).Exist(ctx); err != nil || exists {
		t.Fatalf("expired challenge still present after pruning: %v, %v", exists, err)
	}
}

func fixtureAuthenticatorCode(t *testing.T, seed string, step int64) string {
	t.Helper()
	key, err := mfaEncoding.DecodeString(seed)
	if err != nil {
		t.Fatal(err)
	}
	return authenticatorCode(key, step)
}

func passwordMFAChallenge(t *testing.T, service Service, email string) string {
	t.Helper()
	verified, err := service.Login(t.Context(), email, oidcFixturePassword)
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.IssuePasswordSession(t.Context(), verified)
	if err != nil || result.Challenge == "" || result.Token != "" {
		t.Fatalf("password challenge issue: %v", err)
	}
	return result.Challenge
}
