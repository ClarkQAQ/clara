package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/selected/settings/cloud"
	"clara/internal/testutil"
)

func TestAuthRuntimeTimeouts(t *testing.T) {
	db, err := testutil.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	settings, err := runtimesettings.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	passkeys := &Passkeys{auth: Service{Settings: settings}, attempts: map[string]passkeyAttempt{}}
	for _, duration := range []time.Duration{3*time.Minute + time.Millisecond, 0} {
		values := settings.Current()
		values.Revision++
		values.Overrides.PasskeyTimeout = duration
		settings.PublishCommitted(values)
		want := values.Limits().PasskeyTimeout
		start := time.Now()
		ceremony, err := passkeys.ForOrigin("https://clara.example.test").BeginLogin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var options struct{ Timeout int64 }
		expires := passkeys.attempts[ceremony.ID].data.Expires
		if err := json.Unmarshal([]byte(ceremony.OptionsJSON), &options); err != nil || options.Timeout != want.Milliseconds() || expires.Before(start.Add(want)) || expires.After(time.Now().Add(want)) {
			t.Fatalf("passkey timeout %d, expiry %s, want %s: %v", options.Timeout, expires, want, err)
		}
	}
	// TCP connects, but no application data is returned.
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	cfg := config.Env{
		SecretsConfigKey: testutil.SecretsConfigKey,
		SMTPAddr:         listener.Addr().String(), SMTPFrom: "sender@example.test",
		OIDCProviders: "fixture|http://" + listener.Addr().String() + "|fixture|secret",
	}
	auth := Service{Settings: settings}
	email, err := NewEmailChanges(auth, cfg)
	if err != nil {
		t.Fatal(err)
	}
	flow, err := NewOIDC(auth, cfg)
	if err != nil {
		t.Fatal(err)
	}
	values := settings.Current()
	values.Revision++
	values.Overrides.SMTPTimeout = 40 * time.Millisecond

	values.Overrides.HTTPTimeout = 60 * time.Millisecond
	settings.PublishCommitted(values)

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := email.send(ctx, "recipient@example.test", "Test", "Body"); err == nil || ctx.Err() != nil {
		t.Fatalf("SMTP = %v, caller = %v", err, ctx.Err())
	}
	item := flow.providers["fixture"]
	if _, _, err := flow.begin(ctx, item, attempt{origin: oidcFixtureOrigin}); !errors.Is(err, ErrOIDCUnavailable) || ctx.Err() != nil {
		t.Fatalf("discovery = %v, caller = %v", err, ctx.Err())
	}
	state := strings.Repeat("s", 43)
	flow.attempts[state] = attempt{name: item.name, origin: oidcFixtureOrigin, expires: time.Now().Add(OIDCLoginTTL)}
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, oidcFixtureOrigin+oidcFixtureCallback+"?code=one&state="+state, nil)
	req.AddCookie(&http.Cookie{Name: stateCookie, Value: state})
	err = flow.callback(httptest.NewRecorder(), req, item)
	if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Fatalf("callback = %v, caller = %v", err, ctx.Err())
	}
}
