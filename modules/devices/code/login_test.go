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
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/pkg/appwire"
	"clara/pkg/util/errs"
	"clara/pkg/util/filelock"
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

type loginResult struct {
	session Session
	err     error
}

func startLogin(t *testing.T, ctx context.Context, home, instance string) (string, <-chan loginResult) {
	t.Helper()
	browser := make(chan string, 1)
	result := make(chan loginResult, 1)
	go func() {
		session, err := Login(ctx, home, LoginOptions{Instance: instance, Method: Browser, LocalPage: instance == "", Show: func(link LoginLink) { browser <- link.URL }})
		result <- loginResult{session, err}
	}()
	select {
	case start := <-browser:
		return start, result
	case early := <-result:
		t.Fatalf("login returned before browser authorization: %v", early.err)
	case <-time.After(5 * time.Second):
		t.Fatal("no sign-in link")
	}
	return "", nil
}

func loginFixture(t *testing.T, token string) (*httptest.Server, <-chan map[string]string, <-chan string) {
	t.Helper()
	exchanged := make(chan map[string]string, 4)
	logout := make(chan string, 4)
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
		fmt.Fprintf(w, `{"token":%q,"account_id":"test-account"}`, token)
	})
	mux.HandleFunc("POST /api/desktop/logout", func(w http.ResponseWriter, r *http.Request) {
		logout <- r.Header.Get("Authorization")
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected Cloud request: %s", r.URL.Path)
		http.NotFound(w, r)
	})
	cloud := httptest.NewServer(mux)
	t.Cleanup(cloud.Close)
	return cloud, exchanged, logout
}

func callback(t *testing.T, target, result string) string {
	t.Helper()
	auth, err := url.Parse(target)
	if err != nil || auth.Path != "/desktop/authorize" {
		t.Fatalf("unexpected redirect: %q, %v", target, err)
	}
	query := auth.Query()
	return visit(t, query.Get("redirect_uri")+"?state="+query.Get("state")+"&"+result, nil, http.StatusOK)
}

func TestSharedLoginAndSwitch(t *testing.T) {
	t.Setenv("PATH", "")
	home := t.TempDir()
	if state, err := ReadSession(home); err != nil || state != (Session{}) {
		t.Fatalf("unexpected session before sign-in: %v", err)
	}
	old, exchanges, revoked := loginFixture(t, "old-token")
	ctx := t.Context()
	start, done := startLogin(t, ctx, home, "")
	if !strings.Contains(visit(t, start, nil, 200), "Cloud 地址") {
		t.Fatal("missing origin input")
	}
	if !strings.Contains(visit(t, start, url.Values{"instance": {"https://cloud.test/path"}}, 200), "有效") {
		t.Fatal("invalid origin accepted")
	}
	target := visit(t, start, url.Values{"instance": {old.URL + "/"}}, 303)
	auth, err := url.Parse(target)
	if err != nil || !strings.HasPrefix(target, old.URL+"/desktop/authorize?") {
		t.Fatalf("unexpected redirect: %q, %v", target, err)
	}
	redirect := auth.Query().Get("redirect_uri")
	visit(t, redirect+"?state=wrong&code=abc", nil, 400)
	wait, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
	defer cancel()
	if _, err := Login(wait, home, LoginOptions{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting login: %v", err)
	}
	if !strings.Contains(callback(t, target, "code=abc"), "授权成功") {
		t.Fatal("authorization failed")
	}
	login := receive(t, done)
	first := login.session
	if login.err != nil || first.Account != "test-account" || first.Token != "old-token" || first.Instance != old.URL || first.Device == "" {
		t.Fatalf("unexpected login result: %v", login.err)
	}
	exchange := receive(t, exchanges)
	hash := sha256.Sum256([]byte(exchange["code_verifier"]))
	if exchange["code"] != "abc" || exchange["redirect_uri"] != redirect || exchange["device_id"] != first.Device ||
		exchange["platform"] != runtime.GOOS || exchange["device_name"] == "" ||
		auth.Query().Get("code_challenge") != base64.RawURLEncoding.EncodeToString(hash[:]) {
		t.Fatalf("unexpected exchange: %+v", exchange)
	}
	for _, origin := range []string{"", old.URL + "/"} {
		if next, err := Login(ctx, home, LoginOptions{Instance: origin}); err != nil || next != first {
			t.Fatalf("did not reuse login: %v", err)
		}
	}
	next, _, logout := loginFixture(t, "next-token")
	start, done = startLogin(t, ctx, home, next.URL)
	if !strings.Contains(callback(t, visit(t, start, nil, 303), "error=access_denied"), "已取消授权") || receive(t, done).err == nil {
		t.Fatal("browser refusal accepted")
	}
	if current, err := ReadSession(home); err != nil || current != first || len(revoked) != 0 {
		t.Fatal("refused switch lost previous login")
	}
	start, done = startLogin(t, ctx, home, next.URL)
	callback(t, visit(t, start, nil, 303), "code=next")
	switched := receive(t, done)
	if switched.err != nil || switched.session.Instance != next.URL || switched.session.Device != first.Device || switched.session.Token != "next-token" || receive(t, revoked) != "Bearer old-token" {
		t.Fatalf("switch failed: %v", switched.err)
	}
	if err := Invalidate(ctx, home, first.Token); err != nil {
		t.Fatal(err)
	}
	if current, err := ReadSession(home); err != nil || current != switched.session {
		t.Fatal("stale rejection removed new login")
	}
	if err := Logout(ctx, home); err != nil || receive(t, logout) != "Bearer next-token" {
		t.Fatalf("logout: %v", err)
	}
	if current, err := ReadSession(home); err != nil || current != (Session{Device: first.Device, Instance: next.URL}) {
		t.Fatal("logout did not retain only identity and origin")
	}
	if err := Logout(ctx, home); err != nil || len(logout) != 0 {
		t.Fatal("logout was not idempotent")
	}
}

func TestQuitDuringSignIn(t *testing.T) {
	t.Setenv("PATH", "")
	for _, timeout := range []bool{false, true} {
		t.Run(fmt.Sprintf("timeout=%v", timeout), func(t *testing.T) {
			home := t.TempDir()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			want := context.Canceled
			if timeout {
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, 250*time.Millisecond)
				defer stop()
				want = context.DeadlineExceeded
			}
			start, done := startLogin(t, ctx, home, "")
			if !timeout {
				cancel()
			} else {
				wait, stop := context.WithTimeout(t.Context(), 2*time.Second)
				defer stop()
				_, err := Login(wait, home, LoginOptions{Show: func(LoginLink) { t.Error("waiting process opened another browser") }})
				if err == nil || errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("waiting process did not stop after timeout: %v", err)
				}
			}
			if got := receive(t, done); !errors.Is(got.err, want) || got.session.Token != "" {
				t.Fatalf("sign-in cancellation: %v", got.err)
			}
			request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, start, nil)
			if err != nil {
				t.Fatal(err)
			}
			if response, err := cloudHTTP.Do(request); err == nil {
				response.Body.Close()
				t.Fatal("authorization endpoint still active after exit")
			}
			lock, err := filelock.Try(filepath.Join(CloudDir(home), "login.lock"))
			if err != nil {
				t.Fatal(err)
			}
			lock.Close()
		})
	}
}

func TestLoginWriteFailure(t *testing.T) {
	t.Setenv("PATH", "")
	home := t.TempDir()
	cloud, _, logout := loginFixture(t, "discarded")
	start, done := startLogin(t, t.Context(), home, cloud.URL)
	if err := os.Mkdir(sessionFile(home), 0700); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(callback(t, visit(t, start, nil, 303), "code=next"), "授权失败") {
		t.Fatal("browser reported success when state could not be saved")
	}
	if got := receive(t, done); got.err == nil || got.session.Token != "" {
		t.Fatal("credential persistence failure reported as success")
	}
	if receive(t, logout) != "Bearer discarded" {
		t.Fatal("failed sign-in left an active session")
	}
}

func storeFixture(t *testing.T, instance string) (string, Session) {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(CloudDir(home), 0700); err != nil {
		t.Fatal(err)
	}
	session := Session{Device: randomKey(), Instance: instance, Account: "account", Token: "token"}
	if err := saveSession(t.Context(), home, session); err != nil {
		t.Fatal(err)
	}
	return home, session
}

func TestOlderCloudCommandKeepsDeviceLogin(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer cancel()
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		var hello appwire.DesktopHello
		if err := wsjson.Read(ctx, conn, &hello); err != nil || !hello.OutputChunks {
			t.Errorf("invalid hello: %+v, %v", hello, err)
			return
		}
		for _, request := range []appwire.DesktopRequest{
			{Method: "state", Enabled: true},
			{Method: "exec", ID: 1, Command: "echo old", Path: ".", MaxOutput: 1024},
			{Method: "stat", ID: 2, Path: "."},
		} {
			if err := wsjson.Write(ctx, conn, request); err != nil {
				t.Error(err)
				return
			}
			if request.ID == 0 {
				continue
			}
			var response appwire.DesktopResponse
			if err := wsjson.Read(ctx, conn, &response); err != nil || response.ID != request.ID {
				t.Errorf("device response: %+v, %v", response, err)
				return
			}
			if request.Method == "exec" && (response.Code != errs.CodeUnsupported || !strings.Contains(response.Error, "Clara Cloud")) {
				t.Errorf("unsupported command: %+v", response)
			}
			if request.Method == "stat" && (response.Code != "" || response.Entry == nil) {
				t.Errorf("file access: %+v", response)
			}
		}
	}))
	defer cloud.Close()
	home, original := storeFixture(t, cloud.URL)
	if err := Run(ctx, home, nil, nil); err != nil || ctx.Err() != context.Canceled {
		t.Fatalf("device stopped: %v, %v", err, ctx.Err())
	}
	if current, err := ReadSession(home); err != nil || current != original {
		t.Fatalf("changed shared login: %v", err)
	}
}

func TestRevocationAndReconnect(t *testing.T) {
	for _, test := range []string{"unauthorized", "policy-violation", "reconnect", "proxy"} {
		t.Run(test, func(t *testing.T) {
			var attempts atomic.Int32
			cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if test == "unauthorized" {
					w.Header().Set("Clara-Error-Code", "login_required")
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				if test == "proxy" && attempts.Add(1) == 1 {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				if test == "reconnect" && attempts.Add(1) == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.CloseNow()
				var hello appwire.DesktopHello
				if err := wsjson.Read(r.Context(), conn, &hello); err != nil || hello.Home == "" {
					t.Errorf("invalid hello: %v", err)
					return
				}
				_ = conn.Close(websocket.StatusPolicyViolation, "revoked")
			}))
			defer cloud.Close()
			home, _ := storeFixture(t, cloud.URL)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			updates := make(chan State, 16)
			if err := Run(ctx, home, nil, func(state State) { updates <- state }); !errors.Is(err, ErrRevoked) {
				t.Fatalf("device did not stop on revocation: %v", err)
			}
			if receive(t, updates) != Connecting || (test == "reconnect" || test == "proxy") && receive(t, updates) != Reconnecting || receive(t, updates) != Disconnected {
				t.Fatal("unexpected reconnect sequence")
			}
			if current, err := ReadSession(home); err != nil || current.Account != "" || current.Token != "" {
				t.Fatal("revoked session retained")
			}
		})
	}
}

func TestOfflineLogout(t *testing.T) {
	cloud := httptest.NewServer(http.NotFoundHandler())
	cloud.Close()
	home, original := storeFixture(t, cloud.URL)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	updates := make(chan State, 16)
	done := make(chan error, 1)
	go func() { done <- Run(ctx, home, nil, func(state State) { updates <- state }) }()
	if receive(t, updates) != Connecting || receive(t, updates) != Reconnecting {
		t.Fatal("offline connection was not retried")
	}
	if err := Run(ctx, home, nil, nil); !errors.Is(err, filelock.ErrBusy) {
		t.Fatalf("duplicate device start: %v", err)
	}
	if err := Logout(ctx, home); err == nil || !strings.Contains(err.Error(), "signed out locally") {
		t.Fatalf("missing remote logout failure: %v", err)
	}
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
	if current, err := ReadSession(home); err != nil || current != (Session{Device: original.Device, Instance: original.Instance}) {
		t.Fatal("offline logout did not persist")
	}
}

func TestDeviceTimeoutOverrides(t *testing.T) {
	parent := t.Context()
	if defaults := timeouts(parent); defaults.Login != 5*time.Minute || defaults.Request != time.Minute {
		t.Fatalf("unexpected defaults: %+v", defaults)
	}
	settings := Timeouts{Login: time.Hour, Request: 20 * time.Millisecond}
	ctx := WithTimeouts(parent, settings)
	if timeouts(ctx) != settings {
		t.Fatal("device timeouts did not propagate")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	if err := checkCloud(ctx, server.URL); !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Fatalf("request deadline: %v, parent: %v", err, ctx.Err())
	}
}
