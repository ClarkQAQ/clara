package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/accountmfa"
	"clara/ent/cloud/desktoplogincode"
	"clara/ent/cloud/session"
	"clara/internal/apperror"
)

const desktopCodeTTL = 5 * time.Minute
const DesktopNameLimit = 80

var ErrDesktopLoginRequest = apperror.New("invalid_request", "Invalid desktop sign-in request")

func NormalizeDesktopName(name string) string {
	return strings.Join(strings.FieldsFunc(name, func(ch rune) bool {
		return unicode.IsControl(ch) || unicode.IsSpace(ch)
	}), " ")
}

func (s Service) AuthorizeDesktop(ctx context.Context, authorization, redirectURI, challenge string) (string, error) {
	if !validDesktopRedirect(redirectURI) || !validDesktopKey(challenge) {
		return "", ErrDesktopLoginRequest
	}
	source := sessionDigest(authorization)
	if err := s.checkSessionAdmission(ctx, source); err != nil {
		return "", err
	}
	code, err := randomToken()
	if err != nil {
		return "", err
	}
	err = s.write(ctx, func(tx *ent.Tx) error {
		browser, err := desktopBrowserSession(ctx, tx, source)
		if err != nil {
			return err
		}
		return tx.DesktopLoginCode.Create().SetID(digest(code)).SetSourceSession(browser.ID).
			SetRedirectURI(redirectURI).SetCodeChallenge(challenge).
			SetExpiresAt(time.Now().Add(desktopCodeTTL).UnixMilli()).Exec(ctx)
	})
	if err != nil {
		return "", err
	}
	return code, nil
}

func (s Service) ExchangeDesktopCode(ctx context.Context, redirectURI, code, verifier string, client SessionClient) (string, error) {
	if !validDesktopRedirect(redirectURI) || !validDesktopVerifier(verifier) || len(code) != 64 || !validDesktopKey(client.ID) {
		return "", ErrDesktopLoginRequest
	}
	hash := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(hash[:])
	grantID := digest(code)
	prior, err := s.DB.DesktopLoginCode.Query().Where(desktoplogincode.IDEQ(grantID),
		desktoplogincode.RedirectURIEQ(redirectURI), desktoplogincode.ExpiresAtGT(time.Now().UnixMilli())).Only(ctx)
	if ent.IsNotFound(err) {
		return "", ErrCredentials
	}
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare([]byte(prior.CodeChallenge), []byte(challenge)) != 1 {
		return "", ErrCredentials
	}
	if err := s.checkSessionAdmission(ctx, prior.SourceSession); err != nil {
		return "", err
	}
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	err = s.write(ctx, func(tx *ent.Tx) error {
		now := time.Now().UnixMilli()
		grant, err := tx.DesktopLoginCode.Query().Where(desktoplogincode.IDEQ(grantID), desktoplogincode.SourceSessionEQ(prior.SourceSession),
			desktoplogincode.RedirectURIEQ(redirectURI), desktoplogincode.ExpiresAtGT(now)).Only(ctx)
		if ent.IsNotFound(err) {
			return ErrCredentials
		}
		if err != nil {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(grant.CodeChallenge), []byte(challenge)) != 1 {
			return ErrCredentials
		}
		browser, err := desktopBrowserSession(ctx, tx, grant.SourceSession)
		if err != nil {
			return err
		}
		if err := tx.DesktopLoginCode.DeleteOneID(grant.ID).Exec(ctx); err != nil {
			return err
		}
		return issueDesktopSession(ctx, tx, browser, token, client)
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

func issueDesktopSession(ctx context.Context, tx *ent.Tx, browser *ent.Session, token string, client SessionClient) error {
	client.Browser = ""
	switch client.Platform {
	case "darwin", "macos":
		client.Platform = "macos"
	case "windows", "linux":
	default:
		client.Platform = ""
	}
	name := []rune(NormalizeDesktopName(client.DeviceName))
	client.DeviceName = string(name[:min(len(name), DesktopNameLimit)])
	client.authenticatorID = browser.AuthenticatorID
	return issueSession(ctx, tx, browser.AccountID, token, client, true, browser.NostrPubkey)
}

// DesktopSession authenticates Clara Code model requests and device connections.
func (s Service) DesktopSession(ctx context.Context, authorization string) (*ent.Session, error) {
	id := sessionDigest(authorization)
	if id == "" {
		return nil, ErrCredentials
	}
	login, err := s.DB.Session.Query().Where(session.IDEQ(id), session.DesktopEQ(true), session.ClientIDNEQ(""),
		session.HasAccountWith(account.DisabledEQ(false))).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrCredentials
	}
	if err != nil {
		return nil, err
	}
	if err := s.checkAdmissionSource(ctx, login.NostrPubkey, login.AccountID, login.OriginID); err != nil {
		return nil, err
	}
	return login, nil
}

func (s Service) RevokeDesktop(ctx context.Context, authorization string) (string, error) {
	return s.revoke(ctx, authorization, true)
}

func desktopBrowserSession(ctx context.Context, tx *ent.Tx, id string) (*ent.Session, error) {
	row, err := tx.Session.Query().Where(session.IDEQ(id), session.OriginIDEQ(""), session.DesktopEQ(false),
		session.HasAccountWith(account.DisabledEQ(false))).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrCredentials
	}
	if err != nil {
		return nil, err
	}
	authenticator, err := tx.AccountMFA.Query().Where(accountmfa.AccountIDEQ(row.AccountID)).OnlyID(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	if authenticator != "" && authenticator != row.AuthenticatorID {
		return nil, ErrMFAReauthRequired
	}
	return row, nil
}

func validDesktopRedirect(value string) bool {
	redirect, err := url.Parse(value)
	if err != nil || redirect.Scheme != "http" || redirect.Hostname() != "127.0.0.1" {
		return false
	}
	port, err := strconv.ParseUint(redirect.Port(), 10, 16)
	return err == nil && port != 0 && value == "http://127.0.0.1:"+strconv.FormatUint(port, 10)+"/oauth/callback"
}

func validDesktopKey(value string) bool {
	if len(value) != 43 {
		return false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(value)
	return err == nil && len(decoded) == sha256.Size
}

func validDesktopVerifier(value string) bool {
	return len(value) >= 43 && len(value) <= 128 && strings.IndexFunc(value, func(ch rune) bool {
		alphanumeric := ch >= '0' && ch <= '9' || ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z'
		return !alphanumeric && !strings.ContainsRune("-._~", ch)
	}) < 0
}
