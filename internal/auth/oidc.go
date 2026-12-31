package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"clara/internal/apipath"
	"clara/internal/apperror"
	"clara/internal/config"
	store "clara/internal/store/cloud"
	"clara/pkg/util/httputil"
	"clara/pkg/util/weborigin"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

type providerConfig struct {
	name, issuer, client, secret string
}

type attempt struct {
	name, nonce, verifier string
	origin, redirectURI   string
	timezone              string
	client                SessionClient
	purpose               oidcPurpose
	accountID, sessionID  string
	started               time.Time
	expires               time.Time
}

type oidcPurpose int

const (
	oidcSignIn oidcPurpose = iota
	oidcLink
	oidcReauth
)

type OIDC struct {
	auth      Service
	providers map[string]providerConfig
	mu        sync.Mutex
	attempts  map[string]attempt
}

func NewOIDC(auth Service, cfg config.Env) (*OIDC, error) {
	result := &OIDC{auth: auth, providers: map[string]providerConfig{}, attempts: map[string]attempt{}}
	if cfg.OIDCProviders == "" {
		return result, nil
	}
	for item := range strings.SplitSeq(cfg.OIDCProviders, ";") {
		parts := strings.Split(item, "|")
		if len(parts) != 4 || parts[0] == "" || parts[2] == "" || parts[3] == "" {
			return nil, errors.New("invalid OIDC_PROVIDERS entry")
		}
		issuer, err := url.Parse(parts[1])
		if err != nil || !validOIDCIssuer(issuer) {
			return nil, errors.New("invalid OpenID Connect issuer")
		}
		if _, exists := result.providers[parts[0]]; exists {
			return nil, errors.New("duplicate OpenID Connect name")
		}
		result.providers[parts[0]] = providerConfig{parts[0], parts[1], parts[2], parts[3]}
	}
	return result, nil
}

func validOIDCIssuer(issuer *url.URL) bool {
	if issuer.Host == "" || issuer.User != nil || issuer.Fragment != "" {
		return false
	}
	return issuer.Scheme == "https" ||
		issuer.Scheme == "http" && (issuer.Hostname() == "127.0.0.1" || issuer.Hostname() == "localhost")
}

func (o *OIDC) Names() []string {
	if o == nil {
		return nil
	}
	names := make([]string, 0, len(o.providers))
	for name := range o.providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

type OIDCProvider struct {
	Name   string
	Issuer string
}

func (o *OIDC) Providers() []OIDCProvider {
	var providers []OIDCProvider
	for _, name := range o.Names() {
		providers = append(providers, OIDCProvider{Name: name, Issuer: o.providers[name].issuer})
	}
	return providers
}

func (o *OIDC) Issuers() []string {
	var issuers []string
	for _, item := range o.Providers() {
		issuers = append(issuers, item.Issuer)
	}
	return issuers
}

func randomValue() (string, error) {
	var value [32]byte
	_, err := rand.Read(value[:])
	return base64.RawURLEncoding.EncodeToString(value[:]), err
}

func oidcRequestContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	// go-oidc fetches signing keys in a detached context. Bound that request too.
	return oidc.ClientContext(ctx, httputil.Client(timeout)), cancel
}

func discoverOIDC(ctx context.Context, item providerConfig, redirectURI string) (*oidc.Provider, oauth2.Config, error) {
	provider, err := oidc.NewProvider(ctx, item.issuer)
	if err != nil {
		return nil, oauth2.Config{}, err
	}
	return provider, oauth2.Config{
		ClientID: item.client, ClientSecret: item.secret, Endpoint: provider.Endpoint(),
		RedirectURL: redirectURI, Scopes: []string{oidc.ScopeOpenID, "email"},
	}, nil
}

const (
	oidcPath     = apipath.Prefix + "/oidc/"
	stateCookie  = "clara_oidc_state"
	OIDCLoginTTL = 5 * time.Minute
)

var (
	ErrOIDCProvider    = apperror.New("oidc_provider_unavailable", "This external sign-in provider is unavailable")
	ErrOIDCUnavailable = apperror.New("oidc_connection_unavailable", "The external sign-in service is temporarily unreachable")
	ErrOIDCLimit       = apperror.New("oidc_request_limit", "Too many external sign-in requests. Try again later")
	ErrOIDCOrigin      = apperror.New("oidc_origin_invalid", "External sign-in requires a valid Web origin")
)

func (o *OIDC) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	suffix, matched := strings.CutPrefix(r.URL.Path, oidcPath)
	name, action, separated := strings.Cut(suffix, "/")
	if !matched || !separated {
		http.NotFound(w, r)
		return
	}
	item, ok := o.providers[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var err error
	switch action {
	case "start":
		err = o.start(w, r, item)
	case "callback":
		err = o.callback(w, r, item)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		const reason = "oidc_sign_in_failed"
		if r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document" && weborigin.FromRequest(r) != "" {
			http.Redirect(w, r, "/#auth-error="+reason, http.StatusFound)
			return
		}
		apperror.WriteHTTP(w, http.StatusBadRequest, reason, "OpenID Connect sign-in failed. Return to the home page and try again.")
	}
}

func (o *OIDC) start(w http.ResponseWriter, r *http.Request, item providerConfig) error {
	origin := weborigin.FromRequest(r)
	timezone := browserTimezone(r.URL.Query().Get("timezone"))
	client := BrowserSessionClient(r.URL.Query().Get("browser_id"), r.UserAgent())
	destination, cookie, err := o.begin(r.Context(), item, attempt{origin: origin, purpose: oidcSignIn, timezone: timezone, client: client})
	if err != nil {
		return err
	}
	http.SetCookie(w, cookie)
	http.Redirect(w, r, destination, http.StatusFound)
	return nil
}

func (o *OIDC) begin(ctx context.Context, item providerConfig, flow attempt) (string, *http.Cookie, error) {
	if weborigin.Parse(flow.origin) == nil {
		return "", nil, ErrOIDCOrigin
	}
	flow.redirectURI = flow.origin + oidcPath + item.name + "/callback"
	ctx, cancel := oidcRequestContext(ctx, o.auth.Settings.Limits().HTTPTimeout)
	defer cancel()
	_, cfg, err := discoverOIDC(ctx, item, flow.redirectURI)
	if err != nil {
		return "", nil, ErrOIDCUnavailable
	}
	state, err := randomValue()
	if err != nil {
		return "", nil, err
	}
	nonce, err := randomValue()
	if err != nil {
		return "", nil, err
	}
	now := time.Now()
	flow.name, flow.nonce, flow.verifier = item.name, nonce, oauth2.GenerateVerifier()
	flow.started, flow.expires = now, now.Add(OIDCLoginTTL)
	o.mu.Lock()
	for key, attempt := range o.attempts {
		if !attempt.expires.After(now) {
			delete(o.attempts, key)
		}
	}
	if len(o.attempts) >= 2048 {
		o.mu.Unlock()
		return "", nil, ErrOIDCLimit
	}
	o.attempts[state] = flow
	o.mu.Unlock()
	options := []oauth2.AuthCodeOption{oidc.Nonce(nonce), oauth2.S256ChallengeOption(flow.verifier)}
	switch flow.purpose {
	case oidcLink:
		options = append(options, oauth2.SetAuthURLParam("prompt", "select_account"))
	case oidcReauth:
		options = append(options, oauth2.SetAuthURLParam("max_age", "0"), oauth2.SetAuthURLParam("prompt", "login"))
	}
	return cfg.AuthCodeURL(state, options...), oidcStateCookie(state, int(OIDCLoginTTL/time.Second), flow.origin), nil
}

func oidcStateCookie(value string, maxAge int, origin string) *http.Cookie {
	return &http.Cookie{
		Name: stateCookie, Value: value, Path: oidcPath, MaxAge: maxAge,
		HttpOnly: true, Secure: strings.HasPrefix(origin, "https://"), SameSite: http.SameSiteLaxMode,
	}
}

func (o *OIDC) callback(w http.ResponseWriter, r *http.Request, item providerConfig) error {
	cookie, err := r.Cookie(stateCookie)
	state := r.URL.Query().Get("state")
	if err != nil || len(state) != 43 || subtle.ConstantTimeCompare([]byte(state), []byte(cookie.Value)) != 1 {
		return ErrCredentials
	}
	origin := weborigin.FromRequest(r)
	o.mu.Lock()
	flow, ok := o.attempts[state]
	if !ok || flow.origin != origin {
		o.mu.Unlock()
		return ErrCredentials
	}
	delete(o.attempts, state)
	o.mu.Unlock()
	http.SetCookie(w, oidcStateCookie("", -1, flow.origin))
	if flow.name != item.name || !flow.expires.After(time.Now()) {
		return ErrCredentials
	}
	ctx, cancel := oidcRequestContext(r.Context(), o.auth.Settings.Limits().HTTPTimeout)
	defer cancel()
	ctx = store.WithoutDebugLogging(ctx)
	claims, err := o.verifyCallback(ctx, item, flow, r.URL.Query().Get("code"))
	if flow.purpose != oidcSignIn {
		if err == nil {
			err = o.finishAccountFlow(ctx, item, flow, claims)
		}
		http.Redirect(w, r, "/#account-security="+accountFlowStatus(flow.purpose, err), http.StatusFound)
		return nil
	}
	if err != nil {
		return err
	}
	_, result, err := o.auth.oidcLogin(ctx, item.issuer, claims, flow.timezone, flow.client)
	if err != nil {
		return err
	}
	if result.Challenge != "" {
		http.Redirect(w, r, "/#mfa="+result.Challenge, http.StatusFound)
		return nil
	}
	http.Redirect(w, r, "/#auth="+result.Token, http.StatusFound)
	return nil
}

type oidcClaims struct {
	Subject  string `json:"-"`
	Email    string
	Verified bool  `json:"email_verified"`
	AuthTime int64 `json:"auth_time"`
}

func (o *OIDC) verifyCallback(ctx context.Context, item providerConfig, attempt attempt, code string) (oidcClaims, error) {
	var claims oidcClaims
	if code == "" {
		return claims, ErrCredentials
	}
	provider, cfg, err := discoverOIDC(ctx, item, attempt.redirectURI)
	if err != nil {
		return claims, err
	}
	token, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(attempt.verifier))
	if err != nil {
		return claims, err
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return claims, ErrCredentials
	}
	identity, err := provider.Verifier(&oidc.Config{ClientID: item.client}).Verify(ctx, raw)
	if err != nil || subtle.ConstantTimeCompare([]byte(identity.Nonce), []byte(attempt.nonce)) != 1 || identity.Subject == "" {
		return claims, ErrCredentials
	}
	if err := identity.Claims(&claims); err != nil {
		return claims, err
	}
	claims.Subject = identity.Subject
	return claims, nil
}
