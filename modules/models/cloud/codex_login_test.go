package relay

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"clara/internal/selected/account/cloud"
	"clara/internal/selected/audit/cloud"
	"golang.org/x/oauth2"
)

func mockCodexIssuer(t *testing.T, s *Service, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "Bun/1.4.4" || r.Header.Get("Accept") != "*/*" || r.Header.Get("Originator") != "" {
			t.Errorf("unexpected OAuth identity on %s: %q", r.URL.Path, r.UserAgent())
		}
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	s.codex.authURL = server.URL
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.codex.redirect = "http://" + listener.Addr().String() + "/auth/callback"
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeCodexToken(w http.ResponseWriter, account, refresh string) {
	payload, _ := json.Marshal(map[string]any{"https://api.openai.com/auth": map[string]string{"chatgpt_account_id": account}})
	access := "test." + base64.RawURLEncoding.EncodeToString(payload) + "." + refresh
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "refresh_token": refresh, "expires_in": 3600})
}

func TestCodexBrowserOAuthAndChannelDraft(t *testing.T) {
	s := backupRelay(t, 1, "USD")
	ctx := t.Context()
	actor := audit.Actor{Identity: "admin"}
	var hits atomic.Int32
	var challenge atomic.Value
	mockCodexIssuer(t, s, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if challenge.Load() == nil || r.Method != http.MethodPost || r.URL.Path != "/oauth/token" || r.FormValue("code") != "granted" ||
			r.FormValue("grant_type") != "authorization_code" || r.FormValue("redirect_uri") != s.codex.redirect ||
			r.FormValue("client_id") != codexClientID || oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != challenge.Load() {
			t.Error("unexpected Codex token request")
		}
		writeCodexToken(w, "workspace", "original-refresh")
	})
	login, err := s.StartCodexLogin(ctx, actor.Identity, "browser")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(login.AuthorizationURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	challenge.Store(q.Get("code_challenge"))
	if u.Path != "/oauth/authorize" || q.Get("originator") != "pi" || challenge.Load() == "" ||
		q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || q.Get("redirect_uri") != s.codex.redirect {
		t.Fatal("incomplete authorization URL")
	}
	if _, err := s.FinishCodexLogin(ctx, "other", login.DraftID, "granted"); !errors.Is(err, ErrCodexLoginExpired) {
		t.Fatalf("wrong owner: %v", err)
	}
	if _, err := s.FinishCodexLogin(ctx, actor.Identity, login.DraftID, "?code=granted&state=wrong"); !errors.Is(err, ErrCodexCallbackInvalid) {
		t.Fatalf("wrong state: %v", err)
	}
	pending, err := s.FinishCodexLogin(ctx, actor.Identity, login.DraftID, "")
	if err != nil || pending.Status != "pending" || hits.Load() != 0 {
		t.Fatalf("unexpected login: %+v %v", pending, err)
	}
	callback := s.codex.redirect + "?code=granted&state=" + q.Get("state")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, callback, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatalf("callback status %d", response.StatusCode)
	}
	for range 2 {
		got, err := s.AwaitCodexLogin(ctx, actor.Identity, login.DraftID)
		if err != nil || got.Status != "authorized" || got.AccountID != "workspace" || got.ExpiresAt <= time.Now().UnixMilli() {
			t.Fatalf("login: %+v %v", got, err)
		}
	}
	if hits.Load() != 1 {
		t.Fatal("exchanged the same authorization twice")
	}
	value := Channel{Kind: ChannelKindCodex, Enabled: true, Name: "subscription", Models: []string{"custom-id"},
		Keys:    []Key{{Enabled: true, Name: "primary", OAuthDraft: login.DraftID}},
		Headers: []Header{{Name: "x-test", Value: new("header")}}, Parameters: new("invalid")}
	if _, err := s.PutChannel(ctx, audit.Actor{Identity: "other"}, value); !errors.Is(err, ErrCodexLoginExpired) {
		t.Fatalf("wrong draft owner: %v", err)
	}
	if _, err := s.PutChannel(ctx, actor, value); !errors.Is(err, ErrRoute) {
		t.Fatalf("invalid parameters: %v", err)
	}
	value.Parameters = new(`{"service_tier":"auto"}`)
	channel, err := s.PutChannel(ctx, actor, value)
	if err != nil {
		t.Fatal(err)
	}
	key := channel.Keys[0]
	if !slices.Equal(channel.Protocols, []string{"responses"}) || channel.Endpoint != CodexEndpoint || !key.HasSecret ||
		key.ID == "" || key.OAuthDraft != "" || key.AccountID != "workspace" || key.ReauthRequired {
		t.Fatalf("invalid saved channel: %+v", channel)
	}
	if _, err := s.PutChannel(ctx, actor, value); !errors.Is(err, ErrCodexLoginExpired) {
		t.Fatalf("reused consumed draft: %v", err)
	}
	row, err := s.DB.ModelChannel.Get(ctx, channel.ID)
	if err != nil || strings.Contains(row.Config, "original-refresh") || bytes.Contains(row.Credentials, []byte("original-refresh")) {
		t.Fatal("credentials were not encrypted")
	}
	keys, headers, err := s.RevealChannelValues(ctx, actor, channel.ID)
	if err != nil || len(keys) != 0 || headers["X-Test"] != "header" {
		t.Fatal("Codex channel values did not separate headers from OAuth")
	}
	channel.Keys[0].Enabled = false
	disabled, err := s.PutChannel(ctx, actor, channel)
	if err != nil || len(enabledKeys(disabled, "")) != 0 || disabled.Keys[0].ID != key.ID {
		t.Fatalf("disable: %+v %v", disabled, err)
	}
	channel.Keys = nil
	empty, err := s.PutChannel(ctx, actor, channel)
	if err != nil || len(enabledKeys(empty, "")) != 0 {
		t.Fatalf("anonymous Codex route: %+v %v", empty, err)
	}
	if _, err := s.resolveCodex(ctx, Candidate{ChannelID: empty.ID, Model: "custom-id"}, ""); !errors.Is(err, ErrUpstreamUnavailable) {
		t.Fatalf("anonymous grant: %v", err)
	}
	models, err := s.DiscoverModels(ctx, Channel{Kind: ChannelKindCodex})
	if err != nil || !slices.Contains(models, "gpt-6.3-astra") || hits.Load() != 1 {
		t.Fatalf("Codex discovery: %v %v", models, err)
	}
}

func TestCodexDeviceLoginAndCancellation(t *testing.T) {
	s := backupRelay(t, 1, "USD")
	ctx := t.Context()
	var attempts atomic.Int32
	mockCodexIssuer(t, s, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/accounts/deviceauth/usercode":
			_, _ = io.WriteString(w, `{"device_auth_id":"device","user_code":"CODE","interval":"2","expires_in":720}`)
		case "/api/accounts/deviceauth/token":
			var input map[string]string
			if json.NewDecoder(r.Body).Decode(&input) != nil || input["device_auth_id"] != "device" || input["user_code"] != "CODE" {
				t.Error("invalid device poll")
			}
			switch attempts.Add(1) {
			case 1:
				w.WriteHeader(http.StatusForbidden)
			case 2:
				http.Error(w, `{"error":"slow_down"}`, 400)
			case 3:
				_, _ = io.WriteString(w, `{"authorization_code":"authorized","code_verifier":"device-verifier"}`)
			default:
				http.Error(w, `{"error":"access_denied"}`, http.StatusForbidden)
			}
		case "/oauth/token":
			if r.FormValue("code") != "authorized" || r.FormValue("code_verifier") != "device-verifier" || r.FormValue("redirect_uri") != "http://"+r.Host+"/deviceauth/callback" {
				t.Error("invalid device token exchange")
			}
			writeCodexToken(w, "device-account", "device-refresh")
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	})
	login, err := s.StartCodexLogin(ctx, "admin", "device_code")
	if err != nil || login.Interval != 2 || login.VerificationURL != s.codex.authURL+"/codex/device" || login.UserCode != "CODE" ||
		login.ExpiresAt < time.Now().Add(11*time.Minute).UnixMilli() {
		t.Fatalf("device: %+v %v", login, err)
	}
	poll := func() CodexLogin {
		t.Helper()
		status, err := s.FinishCodexLogin(ctx, "admin", login.DraftID, "")
		if err != nil {
			t.Fatal(err)
		}
		return status
	}
	advance := func() {
		s.codex.mu.Lock()
		defer s.codex.mu.Unlock()
		s.codex.drafts[login.DraftID].nextPoll = time.Time{}
	}
	first, second := poll(), poll()
	if first.Status != "pending" || second.Status != "pending" || attempts.Load() != 1 {
		t.Fatal("device polling ignored its interval")
	}
	advance()
	if poll().Interval != 7 {
		t.Fatal("slow_down did not increase the polling interval")
	}
	advance()
	if got := poll(); got.Status != "authorized" || got.AccountID != "device-account" {
		t.Fatalf("device grant: %+v", got)
	}
	_ = s.CancelCodexLogin("admin", login.DraftID)
	if _, err := s.FinishCodexLogin(ctx, "admin", login.DraftID, ""); !errors.Is(err, ErrCodexLoginExpired) {
		t.Fatalf("canceled draft: %v", err)
	}
	login, err = s.StartCodexLogin(ctx, "admin", "device_code")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishCodexLogin(ctx, "admin", login.DraftID, ""); !errors.Is(err, ErrCodexLoginDenied) {
		t.Fatalf("denied: %v", err)
	}
	if values, err := s.Channels(ctx); err != nil || len(values) != 0 {
		t.Fatalf("unexpected channels: %v %v", values, err)
	}
}

func TestCodexManualCallback(t *testing.T) {
	for _, value := range []string{"grant", "grant#nonce", "code=grant&state=nonce", "http://localhost:1455/auth/callback?code=grant&state=nonce"} {
		if code, err := codexCallback(value, "nonce"); code != "grant" || err != nil {
			t.Fatalf("manual callback %q: %s %v", value, code, err)
		}
	}
	for _, value := range []string{"", "grant#other", "code=grant&state=other", "http://localhost:1455/auth/callback?state=nonce"} {
		if _, err := codexCallback(value, "nonce"); !errors.Is(err, ErrCodexCallbackInvalid) {
			t.Fatalf("invalid callback %q: %v", value, err)
		}
	}
	if _, err := codexCallback("?error=access_denied&state=nonce", "nonce"); !errors.Is(err, ErrCodexLoginDenied) {
		t.Fatalf("denied: %v", err)
	}
}

func TestCodexBrowserLoginIdleExpiry(t *testing.T) {
	// An occupied loopback port leaves the manual callback available.
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	redirect := "http://" + listener.Addr().String() + "/auth/callback"
	synctest.Test(t, func(t *testing.T) {
		var s Service
		s.codex.redirect = redirect
		ctx := t.Context()
		login, err := s.StartCodexLogin(ctx, "admin", "browser")
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			time.Sleep(auth.OIDCLoginTTL - time.Second)
			pending, err := s.FinishCodexLogin(ctx, "admin", login.DraftID, "")
			if err != nil || pending.Status != "pending" || pending.ExpiresAt != time.Now().Add(auth.OIDCLoginTTL).UnixMilli() {
				t.Fatalf("browser renewal: %+v %v", pending, err)
			}
		}
		time.Sleep(auth.OIDCLoginTTL)
		synctest.Wait()
		if len(s.codex.drafts) != 0 {
			t.Fatal("abandoned browser login was retained")
		}
		if _, err := s.FinishCodexLogin(ctx, "admin", login.DraftID, ""); !errors.Is(err, ErrCodexLoginExpired) {
			t.Fatalf("expired login: %v", err)
		}
	})
}

func TestCodexCanceledDeviceFlow(t *testing.T) {
	s := backupRelay(t, 1, "USD")
	started := make(chan struct{})
	mockCodexIssuer(t, s, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/accounts/deviceauth/usercode" {
			_, _ = io.WriteString(w, `{"device_auth_id":"id","user_code":"code"}`)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
	})
	ctx := t.Context()
	login, err := s.StartCodexLogin(ctx, "admin", "device_code")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.FinishCodexLogin(ctx, "admin", login.DraftID, "")
		done <- err
	}()
	<-started
	_ = s.CancelCodexLogin("admin", login.DraftID)
	if err := <-done; !errors.Is(err, ErrCodexLoginExpired) {
		t.Fatalf("pending authorization not canceled: %v", err)
	}
}

func TestAwaitCodexLoginCancellation(t *testing.T) {
	s := backupRelay(t, 1, "USD")
	mockCodexIssuer(t, s, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/accounts/deviceauth/usercode" {
			t.Error("unexpected provider check")
		}
		_, _ = io.WriteString(w, `{"device_auth_id":"id","user_code":"code","interval":"30"}`)
	})
	login, err := s.StartCodexLogin(t.Context(), "admin", "device_code")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.AwaitCodexLogin(ctx, "admin", login.DraftID); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := s.AwaitCodexLogin(t.Context(), "other", login.DraftID); !errors.Is(err, ErrCodexLoginExpired) {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.AwaitCodexLogin(t.Context(), "admin", login.DraftID)
		done <- err
	}()
	_ = s.CancelCodexLogin("admin", login.DraftID)
	select {
	case err := <-done:
		if !errors.Is(err, ErrCodexLoginExpired) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("waiter did not stop")
	}
}
