package deviceagent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"clara/pkg/appwire"
	"clara/pkg/util/filelock"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func startConnector(t *testing.T, home string) (chan<- Action, <-chan Status, func()) {
	t.Helper()
	t.Setenv("PATH", "")
	c, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	c.Login.LocalPage = true
	ctx, cancel := context.WithCancel(t.Context())
	actions := make(chan Action, 1)
	updates := make(chan Status, 16)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer c.Close()
		if err := c.Run(ctx, actions, func(s Status) { updates <- s }); err != nil {
			t.Errorf("connector stopped: %v", err)
		}
	}()
	stop := func() {
		cancel()
		receive(t, done)
	}
	t.Cleanup(stop)
	return actions, updates, stop
}

func waitStatus(t *testing.T, updates <-chan Status, want State) Status {
	t.Helper()
	for {
		s := receive(t, updates)
		if s.State == want && (want != SigningIn || s.URL != "") {
			return s
		}
		if s.Err != nil || s.URL != "" {
			t.Fatalf("waiting for %s, got %s: %v", want, s.State, s.Err)
		}
	}
}

func TestConnectorSignOutAndRetry(t *testing.T) {
	cloud, exchanges, revoked := loginFixture(t, "new-token")
	closed := make(chan string, 2)
	cloud.Config.Handler.(*http.ServeMux).HandleFunc("GET /api/desktop/connect", func(w http.ResponseWriter, r *http.Request) {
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
		if !hello.FileTransfers || !hello.VerifiedRemoval {
			t.Errorf("missing move capabilities: %+v", hello)
		}
		if err := wsjson.Write(r.Context(), conn, appwire.DesktopRequest{Method: "state", Enabled: true}); err != nil {
			t.Error(err)
			return
		}
		_, _, _ = conn.Read(r.Context())
		closed <- r.Header.Get("Authorization")
	})
	home, original := storeFixture(t, cloud.URL)
	actions, updates, stop := startConnector(t, home)
	if waitStatus(t, updates, Connected).Instance != cloud.URL {
		t.Fatal("missing connected instance")
	}
	actions <- SignOut
	waitStatus(t, updates, SigningOut)
	if s := waitStatus(t, updates, SignedOut); s.Err != nil {
		t.Fatal(s.Err)
	}
	if receive(t, closed) != "Bearer token" || receive(t, revoked) != "Bearer token" {
		t.Fatal("original connection or login still active")
	}
	if current, err := ReadSession(home); err != nil || current != (Session{Device: original.Device, Instance: cloud.URL}) {
		t.Fatalf("sign-out did not retain only the device and instance: %v", err)
	}
	if other, err := Open(home); !errors.Is(err, filelock.ErrBusy) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("connector lost device lock: %v", err)
	}
	select {
	case s := <-updates:
		t.Fatalf("unexpected transition before sign-in: %s", s.State)
	case <-time.After(25 * time.Millisecond):
	}
	authorize := func(result string) {
		actions <- SignIn
		start := waitStatus(t, updates, SigningIn).URL
		if !strings.Contains(visit(t, start, nil, http.StatusOK), cloud.URL) {
			t.Fatal("missing prefilled URL")
		}
		callback(t, visit(t, start, url.Values{"instance": {cloud.URL}}, http.StatusSeeOther), result)
	}
	authorize("error=access_denied")
	if waitStatus(t, updates, SignedOut).Err == nil || len(exchanges) != 0 {
		t.Fatal("browser refusal did not return to signed out")
	}
	authorize("code=approved")
	waitStatus(t, updates, Connected)
	if receive(t, exchanges)["device_id"] != original.Device {
		t.Fatal("re-authorization changed device identity")
	}
	stop()
	if receive(t, closed) != "Bearer new-token" || len(revoked) != 0 {
		t.Fatal("quitting must disconnect without signing out")
	}
	want := Session{Instance: cloud.URL, Device: original.Device, Account: "test-account", Token: "new-token"}
	if current, err := ReadSession(home); err != nil || current != want {
		t.Fatalf("quit lost the new login: %v", err)
	}
	next, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	next.Close()
}

func TestConnectorOfflineSignOut(t *testing.T) {
	cloud := httptest.NewServer(http.NotFoundHandler())
	cloud.Close()
	home, original := storeFixture(t, cloud.URL)
	actions, updates, _ := startConnector(t, home)
	waitStatus(t, updates, Reconnecting)
	actions <- SignOut
	if waitStatus(t, updates, SignedOut).Err == nil {
		t.Fatal("missing remote logout failure")
	}
	if current, err := ReadSession(home); err != nil || current != (Session{Device: original.Device, Instance: cloud.URL}) {
		t.Fatalf("offline logout did not clear local credentials: %v", err)
	}
}
