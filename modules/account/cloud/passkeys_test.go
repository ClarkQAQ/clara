package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/config"
	"clara/internal/secret"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/postgresfixture"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
)

func TestPasskeyLifecycle(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		testPasskeyLifecycle(t, store.Config{DataRoot: t.TempDir()})
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		testPasskeyLifecycle(t, store.Config{DataRoot: t.TempDir(), DatabaseURL: postgresfixture.DSN(t)})
	})
}

func testPasskeyLifecycle(t *testing.T, databaseConfig store.Config) {
	t.Helper()
	ctx := t.Context()
	db, err := store.Initialize(ctx, databaseConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	const password = "demo passkey password"
	cfg := config.Env{Registration: true, Passkeys: true, SecretsConfigKey: testutil.SecretsConfigKey}
	service := Service{DB: db, Config: cfg}
	account, err := service.Register(ctx, "passkey@example.test", password)
	if err != nil {
		t.Fatal(err)
	}
	box, err := secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	passkeys, err := NewPasskeys(service, cfg, box)
	if err != nil {
		t.Fatal(err)
	}
	keys := passkeys.ForOrigin("https://clara.example.test")
	otherPort := passkeys.ForOrigin("https://clara.example.test:8443")
	otherHost := passkeys.ForOrigin("https://other.clara.example.test")
	if keys == nil || otherPort == nil || otherHost == nil || keys.RPID() != "clara.example.test" || otherPort.RPID() != keys.RPID() {
		t.Fatal("passkeys did not resolve the request origins")
	}
	client := BrowserSessionClient(testBrowserID, "")
	token, err := service.Issue(ctx, account.ID, client)
	if err != nil {
		t.Fatal(err)
	}
	authorization := "Bearer " + token
	if _, err := keys.BeginRegistration(ctx, authorization); !errors.Is(err, ErrSecurityVerification) {
		t.Fatalf("registration without recent verification: %v", err)
	}
	if err := service.VerifySecurityPassword(ctx, authorization, password); err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	device := testPasskey{public: public, private: private, id: []byte("test credential ID"), handle: passkeyUser{account: account}.WebAuthnID()}
	registration, err := keys.BeginRegistration(ctx, authorization)
	if err != nil {
		t.Fatal(err)
	}
	var options protocol.PublicKeyCredentialCreationOptions
	if err := json.Unmarshal([]byte(registration.OptionsJSON), &options); err != nil {
		t.Fatal(err)
	}
	if options.User.Name != account.Email || options.User.DisplayName != "passkey" {
		t.Fatalf("registration identity and display name: %+v", options.User)
	}
	otherToken, err := service.Issue(ctx, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	response := device.registration(t, keys, registration)
	if _, err := keys.FinishRegistration(ctx, "Bearer "+otherToken, registration.ID, "\u6d4b\u8bd5\u5bc6\u94a5", response); !errors.Is(err, ErrPasskeyChallenge) {
		t.Fatalf("registration from another session: %v", err)
	}
	info, err := keys.FinishRegistration(ctx, authorization, registration.ID, "\u6d4b\u8bd5\u5bc6\u94a5", response)
	if err != nil || info.ID == "" || info.RPID != "clara.example.test" || info.CreatedAt == 0 {
		t.Fatalf("finish registration: %+v, %v", info, err)
	}
	if _, err := keys.FinishRegistration(ctx, authorization, registration.ID, "\u6d4b\u8bd5\u5bc6\u94a5", response); !errors.Is(err, ErrPasskeyChallenge) {
		t.Fatalf("registration replay: %v", err)
	}
	if err := keys.Rename(ctx, authorization, info.ID, "\u7b14\u8bb0\u672c"); err != nil {
		t.Fatal(err)
	}
	if err := otherHost.Rename(ctx, authorization, info.ID, "\u8de8\u57df\u6539\u540d"); !ent.IsNotFound(err) {
		t.Fatalf("rename passkey from another relying party: %v", err)
	}
	if err := otherHost.Remove(ctx, authorization, info.ID, nil); !ent.IsNotFound(err) {
		t.Fatalf("remove passkey from another relying party: %v", err)
	}
	if _, err := otherHost.BeginReauth(ctx, authorization); !errors.Is(err, ErrPasskeysUnavailable) {
		t.Fatalf("reauthenticate with a passkey from another relying party: %v", err)
	}
	if err := db.Account.UpdateOneID(account.ID).SetEmail("changed@example.test").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	login, err := keys.BeginLogin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wrongOrigin := device.assertion(t, keys, login, "https://other.example.test", 1, true)
	if _, _, err := keys.FinishLogin(ctx, login.ID, wrongOrigin); !errors.Is(err, ErrPasskeyResponse) {
		t.Fatalf("cross-origin login: %v", err)
	}
	if _, _, err := keys.FinishLogin(ctx, login.ID, device.assertion(t, keys, login, keys.Origin(), 1, true)); !errors.Is(err, ErrPasskeyChallenge) {
		t.Fatalf("login replay after invalid assertion: %v", err)
	}
	login, err = keys.BeginLogin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	withoutUV := device.assertion(t, keys, login, keys.Origin(), 1, false)
	if _, _, err := keys.FinishLogin(ctx, login.ID, withoutUV); !errors.Is(err, ErrPasskeyResponse) {
		t.Fatalf("unverified user login: %v", err)
	}
	login, err = keys.BeginLogin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	passkeys.mu.Lock()
	expired := passkeys.attempts[login.ID]
	expired.data.Expires = time.Now().Add(-time.Second)
	passkeys.attempts[login.ID] = expired
	passkeys.mu.Unlock()
	if _, _, err := keys.FinishLogin(ctx, login.ID, device.assertion(t, keys, login, keys.Origin(), 1, true)); !errors.Is(err, ErrPasskeyChallenge) {
		t.Fatalf("expired login challenge: %v", err)
	}
	login, err = keys.BeginLogin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wrongPort := device.assertion(t, otherPort, login, otherPort.Origin(), 1, true)
	if _, _, err := otherPort.FinishLogin(ctx, login.ID, wrongPort); !errors.Is(err, ErrPasskeyChallenge) {
		t.Fatalf("use login challenge from another port: %v", err)
	}
	keys = passkeys.ForOrigin(keys.Origin())
	loggedIn, signedIn, err := keys.FinishLogin(ctx, login.ID, device.assertion(t, keys, login, keys.Origin(), 1, true), client)
	if err != nil || loggedIn.ID != account.ID || loggedIn.Email != "changed@example.test" {
		t.Fatalf("finish login after email change: %v, %v", loggedIn, err)
	}
	if _, err := service.AuthenticateSession(ctx, authorization); !errors.Is(err, ErrCredentials) {
		t.Fatalf("browser session replaced by passkey login = %v", err)
	}
	loginHeader := "Bearer " + signedIn.Token
	if _, err := service.Authenticate(ctx, loginHeader); err != nil {
		t.Fatal(err)
	}
	if err := keys.Remove(ctx, loginHeader, info.ID, nil); !errors.Is(err, ErrSecurityVerification) {
		t.Fatalf("remove without recent verification: %v", err)
	}
	reauth, err := keys.BeginReauth(ctx, loginHeader)
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.FinishReauth(ctx, loginHeader, reauth.ID, device.assertion(t, keys, reauth, keys.Origin(), 2, true)); err != nil {
		t.Fatal(err)
	}
	portLogin, err := otherPort.BeginLogin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if value, _, err := otherPort.FinishLogin(ctx, portLogin.ID, device.assertion(t, otherPort, portLogin, otherPort.Origin(), 3, true)); err != nil || value.ID != account.ID {
		t.Fatalf("login on another port with the existing relying party credential: %v, %v", value, err)
	}
	row, err := db.Passkey.Get(ctx, info.ID)
	if err != nil || row.Name != "\u7b14\u8bb0\u672c" || row.LastUsedAt == 0 {
		t.Fatalf("passkey metadata: %v, %v", row, err)
	}
	if err := db.Account.UpdateOneID(account.ID).SetPasswordHash("").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := keys.Remove(ctx, loginHeader, info.ID, nil); !errors.Is(err, ErrLastLoginMethod) {
		t.Fatalf("remove only login method: %v", err)
	}
	secondRegistration, err := keys.BeginRegistration(ctx, loginHeader)
	if err != nil {
		t.Fatal(err)
	}
	second := device
	second.id = []byte("second test credential ID")
	secondKey, err := keys.FinishRegistration(ctx, loginHeader, secondRegistration.ID, "\u5907\u7528\u5bc6\u94a5", second.registration(t, keys, secondRegistration))
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for _, id := range []string{info.ID, secondKey.ID} {
		go func() { results <- keys.Remove(ctx, loginHeader, id, nil) }()
	}
	var removed, protected int
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			removed++
		case errors.Is(err, ErrLastLoginMethod):
			protected++
		default:
			t.Fatalf("concurrent removal: %v", err)
		}
	}
	if removed != 1 || protected != 1 {
		t.Fatalf("concurrent removal: %d removed, %d protected", removed, protected)
	}
	remaining, err := db.Passkey.Query().OnlyID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Account.UpdateOneID(account.ID).SetPasswordHash(account.PasswordHash).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := keys.Remove(ctx, loginHeader, remaining, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Passkey.Get(ctx, remaining); !ent.IsNotFound(err) {
		t.Fatalf("removed passkey remains: %v", err)
	}
}

func TestPasskeyRPID(t *testing.T) {
	for input, want := range map[string]string{
		"https://example.test":             "example.test",
		"https://xn--fsqu00a.example:8443": "xn--fsqu00a.example",
		"http://localhost:8080":            "localhost",
		"http://example.test":              "",
		"http://127.0.0.1:8080":            "",
		"https://127.0.0.1:8443":           "",
		"https://co.uk":                    "",
		"https://example.test.":            "",
		"https://example.test/path":        "",
		"https://example.test?test=1":      "",
	} {
		if got := passkeyRPID(input); got != want {
			t.Errorf("passkeyRPID(%q) = %q, want %q", input, got, want)
		}
	}
}

type testPasskey struct {
	public  ed25519.PublicKey
	private ed25519.PrivateKey
	id      []byte
	handle  []byte
}

func (p testPasskey) registration(t *testing.T, keys *PasskeyOrigin, ceremony Ceremony) string {
	t.Helper()
	key, err := webauthncbor.Marshal(map[int]any{1: 1, 3: -8, -1: 6, -2: []byte(p.public)})
	if err != nil {
		t.Fatal(err)
	}
	data := authenticatorData(keys.RPID(), protocol.FlagUserPresent|protocol.FlagUserVerified|protocol.FlagAttestedCredentialData, 0)
	data = append(data, make([]byte, 16)...)
	data = binary.BigEndian.AppendUint16(data, uint16(len(p.id)))
	data = append(data, p.id...)
	data = append(data, key...)
	attestation, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": data})
	if err != nil {
		t.Fatal(err)
	}
	return p.response(t, map[string]string{
		"clientDataJSON":    base64.RawURLEncoding.EncodeToString(clientData(t, ceremony, keys.Origin(), protocol.CreateCeremony)),
		"attestationObject": base64.RawURLEncoding.EncodeToString(attestation),
	})
}

func (p testPasskey) assertion(t *testing.T, keys *PasskeyOrigin, ceremony Ceremony, origin string, counter uint32, userVerified bool) string {
	t.Helper()
	flags := protocol.FlagUserPresent
	if userVerified {
		flags |= protocol.FlagUserVerified
	}
	data := authenticatorData(keys.RPID(), flags, counter)
	client := clientData(t, ceremony, origin, protocol.AssertCeremony)
	clientHash := sha256.Sum256(client)
	signature := ed25519.Sign(p.private, append(append([]byte{}, data...), clientHash[:]...))
	return p.response(t, map[string]string{
		"clientDataJSON":    base64.RawURLEncoding.EncodeToString(client),
		"authenticatorData": base64.RawURLEncoding.EncodeToString(data),
		"signature":         base64.RawURLEncoding.EncodeToString(signature),
		"userHandle":        base64.RawURLEncoding.EncodeToString(p.handle),
	})
}

func (p testPasskey) response(t *testing.T, value map[string]string) string {
	t.Helper()
	id := base64.RawURLEncoding.EncodeToString(p.id)
	data, err := json.Marshal(map[string]any{"id": id, "rawId": id, "type": "public-key", "response": value})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func authenticatorData(rpID string, flags protocol.AuthenticatorFlags, counter uint32) []byte {
	hash := sha256.Sum256([]byte(rpID))
	return binary.BigEndian.AppendUint32(append(hash[:], byte(flags)), counter)
}

func clientData(t *testing.T, ceremony Ceremony, origin string, typ protocol.CeremonyType) []byte {
	t.Helper()
	var options struct{ Challenge string }
	if err := json.Unmarshal([]byte(ceremony.OptionsJSON), &options); err != nil || options.Challenge == "" {
		t.Fatalf("invalid ceremony options: %v", err)
	}
	data, err := json.Marshal(protocol.CollectedClientData{Type: typ, Challenge: options.Challenge, Origin: origin})
	if err != nil {
		t.Fatal(err)
	}
	return data
}
