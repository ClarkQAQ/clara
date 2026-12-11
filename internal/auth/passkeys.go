package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"clara/internal/apperror"
	"clara/internal/audit"
	"clara/internal/config"
	"clara/internal/db/ent"
	"clara/internal/db/ent/passkey"
	"clara/internal/db/entstore"
	"clara/internal/secret"
	"clara/internal/weborigin"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/net/publicsuffix"
)

var (
	ErrPasskeysUnavailable = apperror.New("passkeys_unavailable", "Passkeys are unavailable")
	ErrPasskeyName         = apperror.New("passkey_name_invalid", "The passkey name must contain 1 to 80 characters")
	ErrPasskeyChallenge    = apperror.New("passkey_challenge_expired", "The passkey challenge has expired. Try again")
	ErrPasskeyResponse     = apperror.New("passkey_response_invalid", "The passkey could not be verified. Try again")
	ErrPasskeyLimit        = apperror.New("passkey_limit", "The account has reached its passkey limit")
	ErrPasskeyBusy         = apperror.New("passkey_busy", "Too many passkey verification requests. Try again later")
	ErrPasskeyExists       = apperror.New("passkey_exists", "This passkey is already registered")
)

const (
	passkeyTimeout      = 2 * time.Minute
	passkeyLimit        = 32
	passkeyAttemptLimit = 1024
	passkeyResponseSize = 64 << 10
)

type Passkeys struct {
	auth Service
	box  *secret.Box

	mu       sync.Mutex
	attempts map[string]passkeyAttempt
}

// PasskeyOrigin scopes passkey operations to one WebAuthn relying party origin.
type PasskeyOrigin struct {
	passkeys *Passkeys
	web      *webauthn.WebAuthn
}

type Ceremony struct {
	ID          string
	OptionsJSON string
}

type PasskeyInfo struct {
	ID, Name, RPID        string
	CreatedAt, LastUsedAt int64
}

type passkeyPurpose uint8

const (
	passkeyLogin passkeyPurpose = iota
	passkeyRegistration
	passkeyReauth
)

type passkeyAttempt struct {
	purpose   passkeyPurpose
	sessionID string
	origin    string
	data      webauthn.SessionData
}

func NewPasskeys(auth Service, cfg config.Env, box *secret.Box) (*Passkeys, error) {
	if !cfg.Passkeys {
		return nil, nil
	}
	if box == nil {
		return nil, secret.ErrUnavailable
	}
	return &Passkeys{auth: auth, box: box, attempts: make(map[string]passkeyAttempt)}, nil
}

func (p *Passkeys) ForOrigin(origin string) *PasskeyOrigin {
	if p == nil {
		return nil
	}
	rpID := passkeyRPID(origin)
	if rpID == "" {
		return nil
	}
	timeout := webauthn.TimeoutConfig{Enforce: true, Timeout: passkeyTimeout}
	web, err := webauthn.New(&webauthn.Config{
		RPID:                  rpID,
		RPOrigins:             []string{origin},
		RPDisplayName:         "Clara",
		AttestationPreference: protocol.PreferNoAttestation,
		Timeouts:              webauthn.TimeoutsConfig{Login: timeout, Registration: timeout},
	})
	if err != nil {
		return nil
	}
	return &PasskeyOrigin{passkeys: p, web: web}
}

func passkeyRPID(origin string) string {
	base := weborigin.Parse(origin)
	if base == nil {
		return ""
	}
	host := base.Hostname()
	if protocol.ValidateRPID(host) != nil || strings.HasSuffix(host, ".") || (base.Scheme == "http" && host != "localhost") {
		return ""
	}
	suffix, _ := publicsuffix.PublicSuffix(host)
	if _, err := strconv.Atoi(suffix); host != "localhost" && (suffix == host || err == nil) {
		return ""
	}
	return host
}

func (p *PasskeyOrigin) RPID() string {
	if p == nil {
		return ""
	}
	return p.web.Config.RPID
}

func (p *PasskeyOrigin) Origin() string {
	if p == nil {
		return ""
	}
	return p.web.Config.RPOrigins[0]
}

func (p *PasskeyOrigin) BeginRegistration(ctx context.Context, authorization string) (Ceremony, error) {
	if p == nil {
		return Ceremony{}, ErrPasskeysUnavailable
	}
	user, sessionID, err := p.ceremonyUser(ctx, authorization, true)
	if err != nil {
		return Ceremony{}, err
	}
	if len(user.credentials) >= passkeyLimit {
		return Ceremony{}, ErrPasskeyLimit
	}
	options, data, err := p.web.BeginRegistration(user,
		webauthn.WithExclusions(webauthn.Credentials(user.credentials).CredentialDescriptors()),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{UserVerification: protocol.VerificationRequired}),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithExtensions(webauthn.WithExtensionCredProps()),
	)
	if err != nil {
		return Ceremony{}, err
	}
	return p.saveAttempt(passkeyRegistration, sessionID, *data, options.Response)
}

func (p *PasskeyOrigin) FinishRegistration(ctx context.Context, authorization, attemptID, name, credentialJSON string) (PasskeyInfo, error) {
	data, err := p.consumeAttempt(attemptID, passkeyRegistration, authorization)
	if err != nil {
		return PasskeyInfo{}, err
	}
	name, err = normalizePasskeyName(name)
	if err != nil {
		return PasskeyInfo{}, err
	}
	if len(credentialJSON) > passkeyResponseSize {
		return PasskeyInfo{}, ErrPasskeyResponse
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes([]byte(credentialJSON))
	if err != nil {
		return PasskeyInfo{}, ErrPasskeyResponse
	}
	if err := p.passkeys.auth.checkSessionAdmission(ctx, sessionDigest(authorization)); err != nil {
		return PasskeyInfo{}, err
	}
	var info PasskeyInfo
	err = p.passkeys.auth.write(ctx, func(tx *ent.Tx) error {
		account, _, err := p.passkeys.auth.securitySession(ctx, tx, authorization, true)
		if err != nil {
			return err
		}
		count, err := tx.Passkey.Query().Where(passkey.AccountIDEQ(account.ID), passkey.RpIDEQ(p.RPID())).Count(ctx)
		if err != nil {
			return err
		}
		if count >= passkeyLimit {
			return ErrPasskeyLimit
		}
		credential, err := p.web.CreateCredential(passkeyUser{account: account}, data, parsed)
		if err != nil || !bytes.Equal(credential.ID, parsed.RawID) || (credential.Extensions.RK != nil && !*credential.Extensions.RK) {
			return ErrPasskeyResponse
		}
		credential.Attestation = webauthn.CredentialAttestation{}
		id := base64.RawURLEncoding.EncodeToString(credential.ID)
		ciphertext, err := p.passkeys.sealCredential(account.ID, id, credential)
		if err != nil {
			return err
		}
		info = PasskeyInfo{ID: id, Name: name, RPID: p.RPID(), CreatedAt: time.Now().UnixMilli()}
		err = tx.Passkey.Create().SetID(id).SetAccountID(account.ID).SetRpID(info.RPID).
			SetName(name).SetCredential(ciphertext).SetCreatedAt(info.CreatedAt).Exec(ctx)
		if ent.IsConstraintError(err) {
			return ErrPasskeyExists
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Actor{Identity: account.ID}, "account.passkey.add", account.ID, nil, nil, nil)
	})
	if err != nil {
		return PasskeyInfo{}, err
	}
	return info, nil
}

func (p *PasskeyOrigin) BeginLogin(ctx context.Context) (Ceremony, error) {
	if p == nil {
		return Ceremony{}, ErrPasskeysUnavailable
	}
	if err := ctx.Err(); err != nil {
		return Ceremony{}, err
	}
	options, data, err := p.web.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return Ceremony{}, err
	}
	return p.saveAttempt(passkeyLogin, "", *data, options.Response)
}

func (p *PasskeyOrigin) FinishLogin(ctx context.Context, attemptID, credentialJSON string, clients ...SessionClient) (*ent.Account, SignInResult, error) {
	data, parsed, err := p.assertion(attemptID, passkeyLogin, "", credentialJSON)
	if err != nil {
		return nil, SignInResult{}, err
	}
	var account *ent.Account
	var result SignInResult
	err = p.passkeys.auth.write(ctx, func(tx *ent.Tx) error {
		keyID := base64.RawURLEncoding.EncodeToString(parsed.RawID)
		row, err := tx.Passkey.Query().Where(passkey.IDEQ(keyID), passkey.RpIDEQ(p.RPID())).Only(ctx)
		if ent.IsNotFound(err) {
			return ErrPasskeyResponse
		}
		if err != nil {
			return err
		}
		account, err = p.passkeys.auth.DB.LockAccount(ctx, tx, row.AccountID)
		if ent.IsNotFound(err) || (err == nil && account.Disabled) {
			return ErrPasskeyResponse
		}
		if err != nil {
			return err
		}
		user, err := p.passkeys.loadUser(account, []*ent.Passkey{row})
		if err != nil {
			return err
		}
		_, verified, err := p.web.ValidatePasskeyLogin(func(_, _ []byte) (webauthn.User, error) {
			return user, nil
		}, data, parsed)
		if err != nil {
			return ErrPasskeyResponse
		}
		if err := p.passkeys.updateCredential(ctx, tx, account.ID, user.credentials[0], verified); err != nil {
			return err
		}
		result, err = p.passkeys.auth.signIn(ctx, tx, account.ID, firstSessionClient(clients), passkeyFactor, row.ID)
		return err
	})
	if err != nil {
		return nil, SignInResult{}, err
	}
	return account.Unwrap(), result, nil
}

func (p *PasskeyOrigin) BeginReauth(ctx context.Context, authorization string) (Ceremony, error) {
	if p == nil {
		return Ceremony{}, ErrPasskeysUnavailable
	}
	user, sessionID, err := p.ceremonyUser(ctx, authorization, false)
	if err != nil {
		return Ceremony{}, err
	}
	if len(user.credentials) == 0 {
		return Ceremony{}, ErrPasskeysUnavailable
	}
	options, data, err := p.web.BeginLogin(user, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return Ceremony{}, err
	}
	return p.saveAttempt(passkeyReauth, sessionID, *data, options.Response)
}

func (p *PasskeyOrigin) FinishReauth(ctx context.Context, authorization, attemptID, credentialJSON string) error {
	data, parsed, err := p.assertion(attemptID, passkeyReauth, authorization, credentialJSON)
	if err != nil {
		return err
	}
	if err := p.passkeys.auth.checkSessionAdmission(ctx, sessionDigest(authorization)); err != nil {
		return err
	}
	return p.passkeys.auth.write(ctx, func(tx *ent.Tx) error {
		account, session, err := p.passkeys.auth.securitySession(ctx, tx, authorization, false)
		if err != nil {
			return err
		}
		user, err := p.accountUser(ctx, tx, account)
		if err != nil {
			return err
		}
		for _, credential := range user.credentials {
			if !bytes.Equal(parsed.RawID, credential.ID) {
				continue
			}
			verified, err := p.web.ValidateLogin(user, data, parsed)
			if err != nil {
				return ErrPasskeyResponse
			}
			if err := p.passkeys.updateCredential(ctx, tx, account.ID, credential, verified); err != nil {
				return err
			}
			return markSecurityVerified(ctx, tx, session.ID)
		}
		return ErrPasskeyResponse
	})
}

func (p *PasskeyOrigin) Rename(ctx context.Context, authorization, id, name string) error {
	if p == nil {
		return ErrPasskeysUnavailable
	}
	name, err := normalizePasskeyName(name)
	if err != nil {
		return err
	}
	if err := p.passkeys.auth.checkSessionAdmission(ctx, sessionDigest(authorization)); err != nil {
		return err
	}
	return p.passkeys.auth.write(ctx, func(tx *ent.Tx) error {
		account, _, err := p.passkeys.auth.securitySession(ctx, tx, authorization, true)
		if err != nil {
			return err
		}
		if err := tx.Passkey.UpdateOneID(id).Where(passkey.AccountIDEQ(account.ID), passkey.RpIDEQ(p.RPID())).SetName(name).Exec(ctx); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Actor{Identity: account.ID}, "account.passkey.rename", account.ID, nil, nil, nil)
	})
}

func (p *PasskeyOrigin) Remove(ctx context.Context, authorization, id string, oidcIssuers []string) error {
	if p == nil {
		return ErrPasskeysUnavailable
	}
	if err := p.passkeys.auth.checkSessionAdmission(ctx, sessionDigest(authorization)); err != nil {
		return err
	}
	return p.passkeys.auth.write(ctx, func(tx *ent.Tx) error {
		account, _, err := p.passkeys.auth.securitySession(ctx, tx, authorization, true)
		if err != nil {
			return err
		}
		if err := tx.Passkey.DeleteOneID(id).Where(passkey.AccountIDEQ(account.ID), passkey.RpIDEQ(p.RPID())).Exec(ctx); err != nil {
			return err
		}
		available, err := p.passkeys.auth.hasLoginMethod(ctx, tx, account, p.RPID(), oidcIssuers)
		if err != nil {
			return err
		}
		if !available {
			return ErrLastLoginMethod
		}
		return audit.Record(ctx, tx, audit.Actor{Identity: account.ID}, "account.passkey.remove", account.ID, nil, nil, nil)
	})
}

func (p *PasskeyOrigin) ceremonyUser(ctx context.Context, authorization string, requireRecent bool) (passkeyUser, string, error) {
	if err := p.passkeys.auth.checkSessionAdmission(ctx, sessionDigest(authorization)); err != nil {
		return passkeyUser{}, "", err
	}
	var user passkeyUser
	var sessionID string
	err := p.passkeys.auth.DB.Read(ctx, func(tx *ent.Tx) error {
		account, session, err := p.passkeys.auth.securitySession(ctx, tx, authorization, requireRecent)
		if err != nil {
			return err
		}
		user, err = p.accountUser(ctx, tx, account)
		sessionID = session.ID
		return err
	})
	return user, sessionID, err
}

func (p *PasskeyOrigin) accountUser(ctx context.Context, tx *ent.Tx, account *ent.Account) (passkeyUser, error) {
	keys, err := tx.Passkey.Query().Where(passkey.AccountIDEQ(account.ID), passkey.RpIDEQ(p.RPID())).All(ctx)
	if err != nil {
		return passkeyUser{}, err
	}
	return p.passkeys.loadUser(account, keys)
}

func (p *Passkeys) loadUser(account *ent.Account, rows []*ent.Passkey) (passkeyUser, error) {
	user := passkeyUser{account: account, credentials: make([]webauthn.Credential, 0, len(rows))}
	for _, row := range rows {
		value, err := p.box.OpenText(passkeyScope(account.ID, row.ID), row.Credential)
		if err != nil {
			return passkeyUser{}, err
		}
		var credential webauthn.Credential
		if err := json.Unmarshal([]byte(value), &credential); err != nil {
			return passkeyUser{}, err
		}
		if base64.RawURLEncoding.EncodeToString(credential.ID) != row.ID {
			return passkeyUser{}, errors.New("passkey credential ID does not match its record")
		}
		user.credentials = append(user.credentials, credential)
	}
	return user, nil
}

func (p *Passkeys) updateCredential(ctx context.Context, tx *ent.Tx, accountID string, previous webauthn.Credential, credential *webauthn.Credential) error {
	id := base64.RawURLEncoding.EncodeToString(credential.ID)
	ciphertext, err := p.sealCredential(accountID, id, credential)
	if err != nil {
		return err
	}
	if err := tx.Passkey.UpdateOneID(id).SetCredential(ciphertext).SetLastUsedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
		return err
	}
	if credential.Authenticator.CloneWarning && !previous.Authenticator.CloneWarning {
		return audit.Record(ctx, tx, audit.Actor{Identity: accountID}, "account.passkey.counter_anomaly", accountID, nil, nil, nil)
	}
	return nil
}

func (p *Passkeys) sealCredential(accountID, id string, credential *webauthn.Credential) ([]byte, error) {
	value, err := json.Marshal(credential)
	if err != nil {
		return nil, err
	}
	return p.box.SealText(passkeyScope(accountID, id), string(value))
}

func passkeyScope(accountID, id string) string {
	return "account.passkey/" + accountID + "/" + id
}

func normalizePasskeyName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", ErrPasskeyName
	}
	return name, nil
}

func (p *PasskeyOrigin) saveAttempt(purpose passkeyPurpose, sessionID string, data webauthn.SessionData, options any) (Ceremony, error) {
	encoded, err := json.Marshal(options)
	if err != nil {
		return Ceremony{}, err
	}
	id, err := randomToken()
	if err != nil {
		return Ceremony{}, err
	}
	now := time.Now()
	p.passkeys.mu.Lock()
	defer p.passkeys.mu.Unlock()
	var outstanding, sessionOutstanding int
	for key, attempt := range p.passkeys.attempts {
		if !attempt.data.Expires.After(now) {
			delete(p.passkeys.attempts, key)
			continue
		}
		if (attempt.sessionID == "") == (sessionID == "") {
			outstanding++
		}
		if sessionID != "" && attempt.sessionID == sessionID {
			sessionOutstanding++
		}
	}
	if outstanding >= passkeyAttemptLimit || sessionOutstanding >= 8 {
		return Ceremony{}, ErrPasskeyBusy
	}
	p.passkeys.attempts[id] = passkeyAttempt{purpose: purpose, sessionID: sessionID, origin: p.Origin(), data: data}
	return Ceremony{ID: id, OptionsJSON: string(encoded)}, nil
}

func (p *PasskeyOrigin) consumeAttempt(id string, purpose passkeyPurpose, authorization string) (webauthn.SessionData, error) {
	if p == nil {
		return webauthn.SessionData{}, ErrPasskeysUnavailable
	}
	sessionID := ""
	if purpose != passkeyLogin {
		sessionID = sessionDigest(authorization)
		if sessionID == "" {
			return webauthn.SessionData{}, ErrCredentials
		}
	}
	p.passkeys.mu.Lock()
	defer p.passkeys.mu.Unlock()
	attempt, exists := p.passkeys.attempts[id]
	if !exists || purpose != attempt.purpose || sessionID != attempt.sessionID || p.Origin() != attempt.origin {
		return webauthn.SessionData{}, ErrPasskeyChallenge
	}
	delete(p.passkeys.attempts, id)
	if !attempt.data.Expires.After(time.Now()) {
		return webauthn.SessionData{}, ErrPasskeyChallenge
	}
	return attempt.data, nil
}

func (p *PasskeyOrigin) assertion(id string, purpose passkeyPurpose, authorization, payload string) (webauthn.SessionData, *protocol.ParsedCredentialAssertionData, error) {
	data, err := p.consumeAttempt(id, purpose, authorization)
	if err != nil {
		return data, nil, err
	}
	if len(payload) > passkeyResponseSize {
		return data, nil, ErrPasskeyResponse
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes([]byte(payload))
	if err != nil {
		return data, nil, ErrPasskeyResponse
	}
	return data, parsed, nil
}

type passkeyUser struct {
	account     *ent.Account
	credentials []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte {
	handle := sha256.Sum256([]byte("clara-passkey/" + u.account.ID))
	return handle[:]
}

func (u passkeyUser) WebAuthnName() string {
	return entstore.AccountLabel(u.account.ID, "", u.account.Email, u.account.NostrPubkey)
}

func (u passkeyUser) WebAuthnDisplayName() string {
	return entstore.AccountLabel(u.account.ID, u.account.DisplayName, u.account.Email, u.account.NostrPubkey)
}

func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }
