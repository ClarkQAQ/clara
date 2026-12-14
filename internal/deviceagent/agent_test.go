package deviceagent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/filelock"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"connectrpc.com/connect"
	acp "github.com/coder/acp-go-sdk"
)

func TestActiveTurnStreamingAcrossToolCalls(t *testing.T) {
	run := &execution{}
	w := worker{runs: map[string]*execution{"session": run}}
	update := func(event acp.SessionUpdate) {
		t.Helper()
		if err := w.SessionUpdate(t.Context(), acp.SessionNotification{SessionId: "session", Update: event}); err != nil {
			t.Fatal(err)
		}
	}
	update(acp.UpdateAgentMessageText("progress"))
	if !run.Streaming {
		t.Fatal("expected streaming while producing text")
	}
	for i, status := range []acp.ToolCallStatus{acp.ToolCallStatusFailed, acp.ToolCallStatusCompleted} {
		update(acp.StartToolCall("wait", "wait_agent", acp.WithStartStatus(acp.ToolCallStatusInProgress)))
		if run.Streaming || run.Text != "progress" || run.Tools[i].Status != "in_progress" {
			t.Fatalf("waiting with prior progress: %+v", run.activeTurn)
		}
		update(acp.UpdateToolCall("wait", acp.WithUpdateStatus(status)))
		if run.Tools[i].Status != string(status) || run.Tools[0].Status != "failed" {
			t.Fatalf("incorrect call updated: %+v", run.Tools)
		}
	}
	update(acp.UpdateAgentMessageText("answer"))
	if !run.Streaming || run.Text != "progressanswer" {
		t.Fatal("the next response did not resume streaming")
	}
}

func TestRevokedDeviceSession(t *testing.T) {
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/desktop/connect" || r.URL.Query().Get("device_id") != "existing-device" || r.Header.Get("Authorization") != "Bearer expired" {
			t.Errorf("unexpected device handshake to %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer cloud.Close()

	home := t.TempDir()
	if err := writeJSON(filepath.Join(home, "state.json"), map[string]any{
		"instance": cloud.URL, "account": "account", "device": "existing-device", "menuBar": true, "location": "native",
	}); err != nil {
		t.Fatal(err)
	}
	credentials := &memoryCredentials{token: "expired"}
	agent, err := Open(Options{Home: home, Code: "clara-code", Credentials: credentials})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := agent.Run(ctx); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("revoked session: %v", err)
	}
	if token, err := credentials.Load(cloud.URL); err != nil || token != "" {
		t.Fatalf("expired credential was retained: %v", err)
	}
	if err := agent.ShareFolder(t.TempDir(), true); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("signed-out sharing: %v", err)
	}
}

func TestDeviceHomeOwnership(t *testing.T) {
	options := Options{Home: t.TempDir(), Code: "clara-code", Credentials: &memoryCredentials{}}
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/desktop/status" {
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"version":1}`))
	}))
	defer cloud.Close()
	agent, err := Open(options)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	if _, err := Open(options); !errors.Is(err, filelock.ErrBusy) {
		t.Fatalf("duplicate open: %v", err)
	}
	launched := make(chan struct{})
	login := make(chan error, 1)
	go func() {
		login <- agent.Login(t.Context(), cloud.URL, func(string) error { close(launched); return nil })
	}()
	select {
	case <-launched:
	case err := <-login:
		t.Fatalf("authorization exited before opening the browser: %v", err)
	}
	if err := agent.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-login; !errors.Is(err, context.Canceled) {
		t.Fatalf("close during authorization: %v", err)
	}
	if err := agent.ShareFolder(options.Home, true); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("closed agent: %v", err)
	}
	reopened, err := Open(options)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if agent.config.Device != reopened.config.Device {
		t.Fatal("reopening changed the device identity")
	}
}

type failingSave struct {
	memoryCredentials
	afterSave func() error
}

func (c *failingSave) Save(instance, token string) error {
	if err := c.memoryCredentials.Save(instance, token); err != nil {
		return err
	}
	return c.afterSave()
}

func TestDeviceCredentialAccountSwitch(t *testing.T) {
	credentials := &failingSave{}
	options := Options{Home: t.TempDir(), Code: "clara-code", Credentials: credentials}
	agent, err := Open(options)
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	previous := configuration{Instance: "https://cloud.test", Account: "first", Device: agent.config.Device}
	if err := agent.setConfig(previous); err != nil {
		t.Fatal(err)
	}
	next := previous
	next.Account = "second"
	interrupted := errors.New("credential store interrupted")
	credentials.afterSave = func() error {
		var disk configuration
		if err := readJSON(agent.configFile(), &disk); err != nil || disk != next || agent.config != next {
			t.Fatalf("new token was published before its account: disk=%v, memory=%v, err=%v", disk, agent.config, err)
		}
		return interrupted
	}
	if err := agent.saveLogin(next, "second-token"); !errors.Is(err, interrupted) {
		t.Fatalf("save failure: %v", err)
	}
	if err := agent.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(options)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.Run(t.Context()); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("incomplete login: %v", err)
	}
	credentials.afterSave = func() error { return nil }
	if err := reopened.saveLogin(next, "second-token"); err != nil {
		t.Fatal(err)
	}
	if token, err := credentials.Load(next.Instance); err != nil || token != "second-token" || reopened.config != next {
		t.Fatalf("retried login did not restore the second account: %v", err)
	}
}

func TestDeviceLogoutRetry(t *testing.T) {
	var attempts atomic.Int32
	cloud := httptest.NewServer(connect.NewUnaryHandler(cloudv1connect.CloudServiceLogoutProcedure,
		func(ctx context.Context, req *connect.Request[v1.LogoutRequest]) (*connect.Response[v1.LogoutResponse], error) {
			if req.Header().Get("Authorization") != "Bearer saved" {
				t.Error("missing session credential")
			}
			if attempts.Add(1) == 1 {
				return nil, connect.NewError(connect.CodeUnavailable, errors.New("temporary failure"))
			}
			return connect.NewResponse(&v1.LogoutResponse{}), nil
		}))
	defer cloud.Close()
	credentials := &memoryCredentials{token: "saved"}
	agent, err := Open(Options{Home: t.TempDir(), Code: "clara-code", Credentials: credentials})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	account := configuration{Instance: cloud.URL, Account: "account", Device: agent.config.Device}
	if err := agent.setConfig(account); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := agent.Logout(canceled); err == nil {
		t.Fatal("canceled logout succeeded")
	}
	if err := agent.Logout(t.Context()); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("transient failure: %v", err)
	}
	if token, _ := credentials.Load(cloud.URL); token != "saved" || agent.config != account {
		t.Fatal("transient logout failure discarded the session")
	}
	if err := agent.Logout(t.Context()); err != nil {
		t.Fatal(err)
	}
	if token, _ := credentials.Load(cloud.URL); token != "" || agent.config.Account != "" {
		t.Fatal("revoked session was retained")
	}
}
