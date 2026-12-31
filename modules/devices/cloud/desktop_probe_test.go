package device

import (
	"context"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"clara/internal/selected/account/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/testutil"
	"clara/pkg/appwire"
	"clara/pkg/appwire/desktop"
	"clara/pkg/tool/shell"
	"clara/pkg/util/httputil"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type desktopListener struct{ net.Conn }

func (l desktopListener) Addr() net.Addr { return l.LocalAddr() }
func (l desktopListener) Close() error   { return nil }
func (l *desktopListener) Accept() (net.Conn, error) {
	if l.Conn == nil {
		return nil, net.ErrClosed
	}
	conn := l.Conn
	l.Conn = nil
	return conn, nil
}

func desktopSockets(t *testing.T, onPing func(context.Context, []byte) bool) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	srv, cli := net.Pipe()
	accepted := make(chan *websocket.Conn, 1)
	httpd := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
		}
		accepted <- ws
	})}
	go func() { _ = httpd.Serve(&desktopListener{srv}) }()
	tr := httputil.NewTransport()
	tr.Proxy = nil
	tr.DialContext = func(context.Context, string, string) (net.Conn, error) { return cli, nil }
	//nolint:bodyclose // The WebSocket owns the upgraded response.
	peer, _, err := websocket.Dial(t.Context(), "ws://device.test", &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: httputil.Wrap(tr)}, OnPingReceived: onPing,
	})
	if err != nil {
		t.Fatal(err)
	}
	return <-accepted, peer
}

func TestDesktopCommandDuringHeartbeat(t *testing.T) {
	db, err := testutil.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	settings, err := runtimesettings.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	values := settings.Current()
	values.Revision++
	values.Overrides.HTTPTimeout = time.Second
	settings.PublishCommitted(values)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var pings, checks, calls atomic.Int32
		var revoked atomic.Bool
		cloud, peer := desktopSockets(t, func(context.Context, []byte) bool {
			pings.Add(1)
			return false
		})
		defer cloud.CloseNow()
		defer peer.CloseNow()
		link := &desktopLink{
			ctx: ctx, cancel: cancel, settings: settings, conn: cloud, enabled: true,
			hello: appwire.DesktopHello{OutputChunks: true}, pending: make(map[uint64]*desktop.Reply),
			verify: func(ctx context.Context) error {
				if revoked.Load() {
					return auth.ErrCredentials
				}
				if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) == time.Second && checks.Add(1) > 1 {
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			},
		}
		var s Service
		s.desktops.links = map[desktopKey]*desktopLink{{"user", "device"}: link}
		go link.monitor()
		go func() {
			for {
				var frame appwire.DesktopResponse
				if wsjson.Read(ctx, cloud, &frame) != nil {
					return
				}
				link.mu.Lock()
				if reply := link.pending[frame.ID]; reply != nil && reply.Accept(frame) {
					delete(link.pending, frame.ID)
				}
				link.mu.Unlock()
			}
		}()
		disconnected := make(chan error, 1)
		go func() {
			for {
				var req appwire.DesktopRequest
				if err := wsjson.Read(ctx, peer, &req); err != nil {
					disconnected <- err
					return
				}
				calls.Add(1)
				if req.Method != "exec" || req.Command != "fixture" || !req.OutputChunks {
					t.Errorf("unexpected request %+v", req)
					return
				}
				var result appwire.DesktopResponse
				emit := func(frame appwire.DesktopResponse) error { return wsjson.Write(ctx, peer, frame) }
				if err := desktop.EmitOutput(req.ID, &result, []byte("start"), emit); err != nil {
					return
				}
				if req.ID == 3 {
					revoked.Store(true)
					continue
				}
				const work = 35 * time.Minute
				time.Sleep(min(work, req.Timeout))
				result.ID = req.ID
				result.TimedOut = req.Timeout < work
				if !result.TimedOut {
					if err := desktop.EmitOutput(req.ID, &result, []byte("-finish"), emit); err != nil {
						return
					}
				}
				if err := emit(result); err != nil {
					return
				}
			}
		}()
		// Submit during a pending idle ping whose Pong never arrives.
		time.Sleep(25*time.Second + 500*time.Millisecond)
		for _, timeout := range []time.Duration{45 * time.Minute, 2 * time.Minute} {
			start := time.Now()
			task, stop := context.WithTimeout(ctx, 45*time.Minute)
			result, err := s.DesktopCommand(task, "user", "device", shell.Spec{Command: "fixture", Timeout: timeout})
			stop()
			want := "start-finish"
			if timeout == 2*time.Minute {
				want = "start"
			}
			if err != nil || result.Output != want || result.TimedOut != (timeout == 2*time.Minute) || time.Since(start) != min(35*time.Minute, timeout) {
				t.Fatalf("timeout %v after %v: %+v %v", timeout, time.Since(start), result, err)
			}
		}
		if pings.Load() != 1 || checks.Load() < 80 || calls.Load() != 2 {
			t.Fatalf("pings %d, checks %d, commands %d", pings.Load(), checks.Load(), calls.Load())
		}
		start := time.Now()
		result, err := s.DesktopCommand(ctx, "user", "device", shell.Spec{Command: "fixture", Timeout: 45 * time.Minute})
		if err == nil || result.Output != "start" || time.Since(start) > 25*time.Second || ctx.Err() == nil || calls.Load() != 3 {
			t.Fatalf("revocation after %v: %+v %v", time.Since(start), result, err)
		}
		if err := <-disconnected; websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
			t.Fatalf("revocation: %v", err)
		}
	})
}
