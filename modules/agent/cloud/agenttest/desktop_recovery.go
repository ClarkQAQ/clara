package agenttest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/devices/cloud"
	"clara/internal/testutil/desktopfixture"
	"clara/pkg/appwire"
	corefs "clara/pkg/tool/fs"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const DesktopFixtureID = "ABCD-1234_abcd"

func OfflineDesktop(t *testing.T, s *agent.Service) *ent.Session {
	t.Helper()
	s.Devices = &device.Service{DB: s.DB}
	login := s.DB.Session.Create().SetID("fixture-login").SetAccountID("one").SetDesktop(true).SetClientID(DesktopFixtureID).
		SetDeviceName("Work").SetPlatform("linux").SaveX(t.Context())
	s.DB.DesktopDevice.Create().SetAccountID("one").SetDeviceID(login.ClientID).SetName("Work").SetLastSeenAt(host.Now()).ExecX(t.Context())
	return login
}

func DesktopSocket(t *testing.T, s *agent.Service, login *ent.Session) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		s.Devices.ServeDesktop(r.Context(), login, conn, func(context.Context) error { return nil })
	}))
	t.Cleanup(server.Close)
	//nolint:bodyclose // websocket.Dial owns the handshake body, including on failure.
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.CloseNow(); <-done })
	if err := wsjson.Write(ctx, conn, appwire.DesktopHello{Terminals: true, OutputChunks: true, Home: "/home/work", Shell: "sh"}); err != nil {
		t.Fatal(err)
	}
	var state appwire.DesktopRequest
	if err := wsjson.Read(ctx, conn, &state); err != nil || state.Method != "state" {
		t.Fatalf("handshake %+v %v", state, err)
	}
	for state.Enabled && !s.Devices.DesktopReady(login.AccountID, login.ClientID, login.ID) {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	return conn
}

func DesktopDirectory(t testing.TB, s *agent.Service, id string) (string, corefs.Path) {
	t.Helper()
	dir, path := desktopfixture.Home(t)
	desktopfixture.Connect(t, s.Devices, "one", id)
	return dir, corefs.Path(path)
}
