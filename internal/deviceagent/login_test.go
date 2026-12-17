package deviceagent

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"clara/internal/filelock"
	"clara/pkg/appwire"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for device event")
		var zero T
		return zero
	}
}

type testTray struct {
	actions chan Action
	updates chan Status
	browser chan string
	stop    func()
}

func runTray(t *testing.T, agent *Agent) testTray {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	tray := testTray{actions: make(chan Action, 1), updates: make(chan Status, 32), browser: make(chan string, 4)}
	done := make(chan error, 1)
	go func() {
		done <- agent.Run(ctx, tray.actions, func(address string) error {
			tray.browser <- address
			return nil
		}, func(status Status) { tray.updates <- status })
	}()
	stopped := false
	tray.stop = func() {
		if !stopped {
			stopped = true
			cancel()
			if err := receive(t, done); err != nil {
				t.Error(err)
			}
			if err := agent.Close(); err != nil {
				t.Error(err)
			}
		}
	}
	t.Cleanup(tray.stop)
	return tray
}

func (tray testTray) expect(t *testing.T, state State, instance string) {
	t.Helper()
	if got := receive(t, tray.updates); got.State != state || got.Instance != instance || got.Err != nil {
		t.Fatalf("expected %v on %q, got %+v", state, instance, got)
	}
}

func visit(t *testing.T, address string, form url.Values, status int) string {
	t.Helper()
	method := http.MethodGet
	if form != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(t.Context(), method, address, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	response, err := cloudHTTP.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != status {
		t.Fatalf("expected %d, received %s %q: %v", status, response.Status, body, err)
	}
	if status == http.StatusSeeOther {
		return response.Header.Get("Location")
	}
	return string(body)
}

func TestTrayAuthorizationAndLogout(t *testing.T) {
	home := t.TempDir()
	a, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	tray := runTray(t, a)
	tray.expect(t, SignedOut, "")
	if _, err := Open(home); !errors.Is(err, filelock.ErrBusy) {
		t.Fatalf("second instance: %v", err)
	}
	deviceID := a.config.Device
	exchanged := make(chan map[string]string, 1)
	logout := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/desktop/status", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"version":%d}`, appwire.DesktopVersion)
	})
	mux.HandleFunc("POST /api/desktop/token", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		exchanged <- body
		io.WriteString(w, `{"token":"test-token","account_id":"test-account"}`)
	})
	mux.HandleFunc("GET /api/desktop/connect", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" || r.URL.RawQuery != "version=2" {
			t.Error("unexpected device handshake")
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		var hello appwire.DesktopHello
		if err := wsjson.Read(r.Context(), conn, &hello); err != nil || hello.Home == "" {
			t.Errorf("invalid hello: %+v %v", hello, err)
			return
		}
		for _, enabled := range []bool{true, false, true} {
			if err := wsjson.Write(r.Context(), conn, appwire.DesktopRequest{Method: "state", Enabled: enabled}); err != nil {
				t.Error(err)
				return
			}
		}
		<-conn.CloseRead(r.Context()).Done()
	})
	mux.HandleFunc("POST /api/desktop/logout", func(w http.ResponseWriter, r *http.Request) {
		logout <- r.Header.Get("Authorization")
		w.WriteHeader(http.StatusNoContent)
	})
	cloud := httptest.NewServer(mux)
	defer cloud.Close()
	tray.actions <- Authorize
	tray.expect(t, Authorizing, "")
	start := receive(t, tray.browser)
	if !strings.Contains(visit(t, start, nil, 200), "Cloud 地址") {
		t.Fatal("missing origin input")
	}
	tray.actions <- Authorize
	if receive(t, tray.browser) != start {
		t.Fatal("repeat authorization did not reuse the active callback")
	}
	if !strings.Contains(visit(t, start, url.Values{"instance": {"https://cloud.test/path"}}, 200), "有效") {
		t.Fatal("invalid origin accepted")
	}
	target := visit(t, start, url.Values{"instance": {cloud.URL + "/"}}, 303)
	auth, err := url.Parse(target)
	if err != nil || !strings.HasPrefix(target, cloud.URL+"/desktop/authorize?") {
		t.Fatalf("unexpected redirect: %q, %v", target, err)
	}
	callback := auth.Query().Get("redirect_uri")
	visit(t, callback+"?state=wrong&code=abc", nil, 400)
	if !strings.Contains(visit(t, callback+"?state="+auth.Query().Get("state")+"&code=abc", nil, 200), "授权成功") {
		t.Fatal("authorization failed")
	}
	exchange := receive(t, exchanged)
	hash := sha256.Sum256([]byte(exchange["code_verifier"]))
	if exchange["code"] != "abc" || exchange["redirect_uri"] != callback || exchange["device_id"] != deviceID ||
		exchange["platform"] != runtime.GOOS || exchange["device_name"] == "" ||
		auth.Query().Get("code_challenge") != base64.RawURLEncoding.EncodeToString(hash[:]) {
		t.Fatalf("unexpected exchange: %+v", exchange)
	}
	for _, state := range []State{Connecting, Connected, Paused, Connected} {
		tray.expect(t, state, cloud.URL)
	}
	tray.stop()
	a, err = Open(home)
	if err != nil {
		t.Fatal(err)
	}
	if a.config.Token != "test-token" || a.config.Account != "test-account" || a.config.Device != deviceID {
		t.Fatal("authorization did not survive exit")
	}
	tray = runTray(t, a)
	for _, state := range []State{Connecting, Connected, Paused, Connected} {
		tray.expect(t, state, cloud.URL)
	}
	tray.actions <- Logout
	tray.expect(t, SignedOut, cloud.URL)
	if receive(t, logout) != "Bearer test-token" {
		t.Fatal("device session was not revoked")
	}
	if body, err := os.ReadFile(a.path); err != nil || strings.Contains(string(body), "test-") {
		t.Fatalf("credentials left after logout: %q %v", body, err)
	}
	tray.actions <- Authorize
	tray.expect(t, Authorizing, cloud.URL)
	start = receive(t, tray.browser)
	if !strings.Contains(visit(t, start, nil, 200), cloud.URL) {
		t.Fatal("last used origin missing")
	}
	auth, err = url.Parse(visit(t, start, url.Values{"instance": {cloud.URL}}, 303))
	if err != nil {
		t.Fatal(err)
	}
	visit(t, auth.Query().Get("redirect_uri")+"?state="+auth.Query().Get("state")+"&error=access_denied", nil, 200)
	tray.expect(t, SignedOut, cloud.URL)
	tray.stop()
	if a.config.Device != deviceID || a.config.Account != "" || a.config.Token != "" {
		t.Fatal("unexpected state after cancellation")
	}
}

func TestRevocationAndReconnect(t *testing.T) {
	for _, test := range []string{"unauthorized", "policy-violation", "reconnect"} {
		t.Run(test, func(t *testing.T) {
			connected := make(chan struct{}, 1)
			cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if test == "unauthorized" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				if test == "reconnect" {
					select {
					case connected <- struct{}{}:
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					default:
					}
				}
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.CloseNow()
				var hello appwire.DesktopHello
				if err := wsjson.Read(r.Context(), conn, &hello); err != nil {
					t.Error(err)
					return
				}
				_ = conn.Close(websocket.StatusPolicyViolation, "revoked")
			}))
			defer cloud.Close()
			a, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := a.save(configuration{Device: a.config.Device, Instance: cloud.URL, Account: "acct", Token: "token"}); err != nil {
				t.Fatal(err)
			}
			tray := runTray(t, a)
			tray.expect(t, Connecting, cloud.URL)
			if test == "reconnect" {
				tray.expect(t, Reconnecting, cloud.URL)
			}
			tray.expect(t, SignedOut, cloud.URL)
			tray.stop()
			if a.config.Account != "" || a.config.Token != "" {
				t.Fatal("revoked session retained")
			}
		})
	}
}

func TestOfflineLogout(t *testing.T) {
	home := t.TempDir()
	cloud := httptest.NewServer(http.NotFoundHandler())
	cloud.Close()
	a, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	original := configuration{Device: a.config.Device, Instance: cloud.URL, Account: "account", Token: "token"}
	if err := a.save(original); err != nil {
		t.Fatal(err)
	}
	tray := runTray(t, a)
	tray.expect(t, Connecting, cloud.URL)
	tray.expect(t, Reconnecting, cloud.URL)
	tray.actions <- Logout
	tray.expect(t, SignedOut, cloud.URL)
	tray.stop()

	a, err = Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if a.config != (configuration{Device: original.Device, Instance: original.Instance}) {
		t.Fatal("offline logout did not persist")
	}
}

func TestQuitDuringSignIn(t *testing.T) {
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tray := runTray(t, a)
	tray.expect(t, SignedOut, "")
	tray.actions <- Authorize
	tray.expect(t, Authorizing, "")
	start := receive(t, tray.browser)
	tray.stop()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, start, nil)
	if err != nil {
		t.Fatal(err)
	}
	if response, err := cloudHTTP.Do(request); err == nil {
		response.Body.Close()
		t.Fatal("authorization endpoint still active after exit")
	}
}
