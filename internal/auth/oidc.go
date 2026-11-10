package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	"clara-code/pkg/util/id"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

type providerConfig struct {
	name, issuer, client, secret string
}

type attempt struct {
	name, nonce, verifier string
	expires               time.Time
}

type OIDC struct {
	auth      Service
	base      *url.URL
	providers map[string]providerConfig
	mu        sync.Mutex
	attempts  map[string]attempt
}

var providerName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,40}$`)

func NewOIDC(auth Service, cfg config.Env) (*OIDC, error) {
	result := &OIDC{auth: auth, providers: map[string]providerConfig{}, attempts: map[string]attempt{}}
	if cfg.OIDCProviders == "" {
		return result, nil
	}
	base, err := url.Parse(cfg.PublicURL)
	if err != nil || base.Host == "" || (base.Path != "" && base.Path != "/") || base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Scheme != "https" && !(base.Scheme == "http" && (base.Hostname() == "127.0.0.1" || base.Hostname() == "localhost"))) {
		return nil, errors.New("OIDC requires a valid WEB_PUBLIC_URL")
	}
	result.base = base
	for item := range strings.SplitSeq(cfg.OIDCProviders, ";") {
		parts := strings.Split(item, "|")
		if len(parts) != 4 || !providerName.MatchString(parts[0]) || parts[2] == "" || parts[3] == "" {
			return nil, errors.New("invalid OIDC_PROVIDERS entry")
		}
		issuer, err := url.Parse(parts[1])
		if err != nil || issuer.Host == "" || issuer.User != nil || issuer.Fragment != "" ||
			(issuer.Scheme != "https" && !(issuer.Scheme == "http" && (issuer.Hostname() == "127.0.0.1" || issuer.Hostname() == "localhost"))) {
			return nil, errors.New("invalid OpenID Connect issuer")
		}
		if _, exists := result.providers[parts[0]]; exists {
			return nil, errors.New("duplicate OpenID Connect name")
		}
		result.providers[parts[0]] = providerConfig{parts[0], parts[1], parts[2], parts[3]}
	}
	return result, nil
}

func (o *OIDC) Names() []string {
	names := make([]string, 0, len(o.providers))
	for name := range o.providers {
		names = append(names, name)
	}
	return names
}

func randomValue() (string, error) {
	var value [32]byte
	_, err := rand.Read(value[:])
	return base64.RawURLEncoding.EncodeToString(value[:]), err
}

func (o *OIDC) discovery(ctx context.Context, item providerConfig) (*oidc.Provider, oauth2.Config, error) {
	provider, err := oidc.NewProvider(ctx, item.issuer)
	if err != nil {
		return nil, oauth2.Config{}, err
	}
	return provider, oauth2.Config{ClientID: item.client, ClientSecret: item.secret, Endpoint: provider.Endpoint(),
		RedirectURL: o.base.JoinPath("oidc", item.name, "callback").String(), Scopes: []string{oidc.ScopeOpenID, "email"}}, nil
}

const stateCookie = "clara_oidc_state"

func (o *OIDC) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	route := strings.Split(strings.TrimPrefix(r.URL.Path, "/oidc/"), "/")
	if len(route) != 2 {
		http.NotFound(w, r)
		return
	}
	item, ok := o.providers[route[0]]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var err error
	switch route[1] {
	case "start":
		err = o.start(w, r, item)
	case "callback":
		err = o.callback(w, r, item)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "OpenID Connect 登录失败，请返回首页重试。", http.StatusBadRequest)
	}
}

func (o *OIDC) start(w http.ResponseWriter, r *http.Request, item providerConfig) error {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	_, cfg, err := o.discovery(ctx, item)
	if err != nil {
		return err
	}
	state, err := randomValue()
	if err != nil {
		return err
	}
	nonce, err := randomValue()
	if err != nil {
		return err
	}
	verifier := oauth2.GenerateVerifier()
	o.mu.Lock()
	for key, attempt := range o.attempts {
		if time.Now().After(attempt.expires) {
			delete(o.attempts, key)
		}
	}
	if len(o.attempts) >= 2048 {
		o.mu.Unlock()
		return errors.New("too many login attempts")
	}
	o.attempts[state] = attempt{item.name, nonce, verifier, time.Now().Add(5 * time.Minute)}
	o.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: state, Path: "/oidc/", MaxAge: 300, HttpOnly: true, Secure: o.base.Scheme == "https", SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, cfg.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), http.StatusFound)
	return nil
}

func (o *OIDC) callback(w http.ResponseWriter, r *http.Request, item providerConfig) error {
	cookie, err := r.Cookie(stateCookie)
	state := r.URL.Query().Get("state")
	if err != nil || state == "" || subtle.ConstantTimeCompare([]byte(state), []byte(cookie.Value)) != 1 {
		return ErrCredentials
	}
	o.mu.Lock()
	attempt, ok := o.attempts[state]
	delete(o.attempts, state)
	o.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Path: "/oidc/", MaxAge: -1, HttpOnly: true, Secure: o.base.Scheme == "https", SameSite: http.SameSiteLaxMode})
	if !ok || attempt.name != item.name || time.Now().After(attempt.expires) {
		return ErrCredentials
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	provider, cfg, err := o.discovery(ctx, item)
	if err != nil {
		return err
	}
	token, err := cfg.Exchange(ctx, r.URL.Query().Get("code"), oauth2.VerifierOption(attempt.verifier))
	if err != nil {
		return err
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return ErrCredentials
	}
	identity, err := provider.Verifier(&oidc.Config{ClientID: item.client}).Verify(ctx, raw)
	if err != nil || subtle.ConstantTimeCompare([]byte(identity.Nonce), []byte(attempt.nonce)) != 1 || identity.Subject == "" {
		return ErrCredentials
	}
	var claims struct {
		Email    string
		Verified bool `json:"email_verified"`
	}
	if err := identity.Claims(&claims); err != nil {
		return err
	}
	var account string
	err = o.auth.DB.Atomic(ctx, db.OwnerModules(), func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, "SELECT account_id FROM oidc_identities WHERE issuer=? AND subject=?", item.issuer, identity.Subject).Scan(&account)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) || !claims.Verified || len(claims.Email) > 254 || !strings.Contains(claims.Email, "@") {
			return ErrCredentials
		}
		if _, err := query.New(tx).AccountByEmail(ctx, claims.Email); !errors.Is(err, sql.ErrNoRows) {
			return ErrCredentials
		}
		account = id.New("account")
		if err := insertAccount(ctx, tx, &query.Account{ID: account, Email: strings.ToLower(claims.Email), CreatedAt: time.Now().UnixMilli()}); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO oidc_identities VALUES(?,?,?)", item.issuer, identity.Subject, account)
		return err
	})
	if err != nil {
		return err
	}
	session, err := o.auth.Issue(ctx, account)
	if err != nil {
		return err
	}
	destination := *o.base
	destination.Fragment = fmt.Sprintf("auth=%s", session)
	http.Redirect(w, r, destination.String(), http.StatusFound)
	return nil
}
