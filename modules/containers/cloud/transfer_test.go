package container

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"clara/internal/selected/containers/cloud/node"
	"clara/pkg/tool/shell"
	"clara/pkg/util/httputil"
	"clara/pkg/util/jsonstream"
	"clara/pkg/util/transferidle"
	"github.com/coder/websocket"
)

// pipeListener lets a real HTTP upgrade run entirely on the virtual clock.
type pipeListener struct{ net.Conn }

func (l pipeListener) Addr() net.Addr { return l.LocalAddr() }
func (l pipeListener) Close() error   { return nil }
func (l *pipeListener) Accept() (net.Conn, error) {
	if l.Conn == nil {
		return nil, net.ErrClosed
	}
	c := l.Conn
	l.Conn = nil
	return c, nil
}

func TestNodeStreamsSurviveDelayedPong(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		srv, cli := net.Pipe()
		defer srv.Close()
		defer cli.Close()
		accepted := make(chan *websocket.Conn, 1)
		server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
			}
			accepted <- ws
		})}
		go func() { _ = server.Serve(&pipeListener{srv}) }()
		tr := httputil.NewTransport()
		tr.Proxy = nil
		tr.DialContext = func(context.Context, string, string) (net.Conn, error) { return cli, nil }
		//nolint:bodyclose // The upgraded connection owns the response.
		peer, _, err := websocket.Dial(ctx, "ws://node.test", &websocket.DialOptions{
			HTTPClient:     &http.Client{Transport: httputil.Wrap(tr)},
			OnPingReceived: func(context.Context, []byte) bool { time.Sleep(12 * time.Second); return true },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer peer.CloseNow()
		cloud := <-accepted
		defer cloud.CloseNow()
		var calls atomic.Int32
		aborted := make(chan struct{})
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var q node.Request
			if _, err := jsonstream.Decode(r.Body, &q); err != nil || r.ProtoMajor != 2 {
				t.Errorf("request: %v %v", r.Proto, err)
				return
			}
			calls.Add(1)
			if json.NewEncoder(w).Encode(node.Reply{Stream: true}) != nil {
				return
			}
			w.(http.Flusher).Flush()
			if q.Path == "/stalled" {
				<-r.Context().Done()
				close(aborted)
				return
			}
			for _, b := range "done" {
				time.Sleep(8 * time.Second)
				if _, err := io.WriteString(w, string(b)); err != nil {
					return
				}
				w.(http.Flusher).Flush()
			}
		})
		go httputil.ServeReverseHTTP2(ctx, websocket.NetConn(ctx, peer, websocket.MessageBinary), handler, nil)
		client, err := httputil.ReverseHTTP2Client(ctx, websocket.NetConn(ctx, cloud, websocket.MessageBinary), "node:80", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		remote := &remoteClient{Client: node.Remote{Conn: client}}
		s := new(Service)
		transfer := transferidle.WithTimeout(ctx, 18*time.Second)
		read := func(path string) io.ReadCloser {
			out, err := s.transfer(transfer, remote, node.Request{Op: "read", Path: path}, nil)
			if err != nil {
				t.Fatal(err)
			}
			return out.Body
		}
		stalled := read("/stalled")
		active := read("/active")
		defer active.Close()
		defer stalled.Close()
		start := time.Now()
		stopped := make(chan error, 1)
		go func() { _, err := io.Copy(io.Discard, stalled); stopped <- err }()
		var b []byte
		complete := make(chan error, 1)
		go func() {
			var err error
			b, err = io.ReadAll(active)
			complete <- err
		}()
		if !remote.probe.Healthy(ctx, 3*time.Second, nil, cloud.Ping) || time.Since(start) != 0 {
			t.Fatalf("probe interrupted active streams after %s", time.Since(start))
		}
		probe, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		if err := cloud.Ping(probe); err != nil || time.Since(start) != 12*time.Second {
			t.Fatalf("ping after %s: %v", time.Since(start), err)
		}
		if err := <-stopped; !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 18*time.Second {
			t.Fatalf("stalled after %s: %v", time.Since(start), err)
		}
		<-aborted
		if err := <-complete; err != nil || string(b) != "done" || calls.Load() != 2 || client.Err() != nil || time.Since(start) < 32*time.Second {
			t.Fatalf("other stream = %q, %v, calls %d, connection %v", b, err, calls.Load(), client.Err())
		}
	})
}

func TestNodeReconnectKeepsCompletedUpload(t *testing.T) {
	w, err := node.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	connections := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(rw, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		select {
		case connections <- ws:
		case <-ctx.Done():
			ws.CloseNow()
		}
	}))
	defer server.Close()
	var disconnects atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Connect(ctx, server.URL, "node", "token", func(error) { disconnects.Add(1) })
	}()
	defer func() { cancel(); <-done }()
	connect := func() (*websocket.Conn, node.Remote) {
		t.Helper()
		select {
		case ws := <-connections:
			h2, err := httputil.ReverseHTTP2Client(ctx, websocket.NetConn(ctx, ws, websocket.MessageBinary), "node:80", nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { h2.Close() })
			return ws, node.Remote{Conn: h2}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return nil, node.Remote{}
		}
	}
	first, remote := connect()
	const data = "first-and-only"
	uploaded, err := remote.Call(ctx, node.Request{Op: "receive", Path: "upload"}, strings.NewReader(data))
	if err != nil || uploaded.Next != int64(len(data)) {
		t.Fatalf("first upload %d: %v", uploaded.Next, err)
	}
	first.CloseNow()
	_, remote = connect()
	offset, err := remote.Call(ctx, node.Request{Op: "offset", Path: "upload"}, nil)
	if err != nil || offset.Next != uploaded.Next || disconnects.Load() != 1 {
		t.Fatalf("offset after reconnect %d, disconnects %d: %v", offset.Next, disconnects.Load(), err)
	}
}

type delayedDownload struct{ closed atomic.Int32 }

func (d *delayedDownload) Call(ctx context.Context, _ node.Request, _ io.Reader) (node.Reply, error) {
	select {
	case <-ctx.Done():
		return node.Reply{}, ctx.Err()
	case <-time.After(time.Minute):
		return node.Reply{Body: d}, nil
	}
}

func (d *delayedDownload) Read([]byte) (int, error) {
	for d.closed.Load() == 0 {
		time.Sleep(time.Second)
	}
	return 0, io.ErrClosedPipe
}

func (d *delayedDownload) Close() error {
	d.closed.Add(1)
	return nil
}

func TestContainerReadFirstByteAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := new(Service)
		ctx := transferidle.WithTimeout(t.Context(), 3*time.Second)
		src := new(delayedDownload)
		start := time.Now()
		if _, err := s.transfer(ctx, src, node.Request{Op: "read"}, nil); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 3*time.Second {
			t.Fatalf("first byte after %v: %v", time.Since(start), err)
		}
		out, err := s.transfer(ctx, src, node.Request{Op: "export"}, nil)
		if err != nil {
			t.Fatal("archive creation interrupted", err)
		}
		if _, err := io.ReadAll(out.Body); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("archive stalled read", err)
		}
		if err := out.Body.Close(); err != nil || src.closed.Load() != 1 {
			t.Fatalf("closed %d times: %v", src.closed.Load(), err)
		}
	})
}

type uploadNode struct{ delay time.Duration }

func (w uploadNode) Call(ctx context.Context, q node.Request, r io.Reader) (node.Reply, error) {
	if _, err := io.Copy(io.Discard, r); err != nil {
		return node.Reply{}, err
	}
	select {
	case <-ctx.Done():
		return node.Reply{}, ctx.Err()
	case <-time.After(w.delay):
		return node.Reply{}, nil
	}
}

func TestContainerUploadIdleOverride(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := transferidle.WithUploadTimeout(t.Context(), 2*time.Minute)
		reader, writer := io.Pipe()
		defer reader.Close()
		go func() {
			defer writer.Close()
			for range 3 {
				time.Sleep(90 * time.Second)
				if _, err := io.WriteString(writer, "x"); err != nil {
					return
				}
			}
		}()
		s := new(Service)
		if _, err := s.transfer(ctx, uploadNode{3 * time.Minute}, node.Request{Op: "write"}, reader); err != nil {
			t.Fatal(err)
		}
	})
}

func TestContainerCommitOutlivesTransferIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := new(Service)
		ctx := transferidle.WithTimeout(t.Context(), time.Second)
		if _, err := s.transfer(ctx, uploadNode{2 * time.Minute}, node.Request{Op: "write"}, strings.NewReader("body")); err != nil {
			t.Fatal(err)
		}
	})
}

func TestRemoteCommandRuntime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		server, client := net.Pipe()
		defer server.Close()
		defer client.Close()
		var calls atomic.Int32
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var q node.Request
			if _, err := jsonstream.Decode(r.Body, &q); err != nil || q.Op != "shell" || q.Shell == nil || q.Shell.Command != "fixture" {
				t.Errorf("unexpected command %+v: %v", q, err)
				return
			}
			calls.Add(1)
			run, stop := context.WithTimeout(r.Context(), q.Shell.Timeout)
			defer stop()
			result := &shell.CommandResult{Output: "start", Timeout: q.Shell.Timeout}
			select {
			case <-time.After(35 * time.Minute):
				result.Output += "-finish"
			case <-run.Done():
				result.TimedOut = errors.Is(run.Err(), context.DeadlineExceeded)
			}
			if err := json.NewEncoder(w).Encode(node.Reply{Shell: result}); err != nil {
				t.Error(err)
			}
		})
		go httputil.ServeReverseHTTP2(ctx, server, handler, nil)
		conn, err := httputil.ReverseHTTP2Client(ctx, client, "node:80", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		remote := &remoteClient{Client: node.Remote{Conn: conn}}
		for i, limit := range []time.Duration{45 * time.Minute, 2 * time.Minute} {
			start := time.Now()
			task, stop := context.WithTimeout(ctx, 45*time.Minute)
			go func() {
				time.Sleep(15 * time.Second)
				if !remote.probe.Healthy(ctx, time.Second, nil, func(context.Context) error {
					t.Error("unexpected ping during command")
					return context.DeadlineExceeded
				}) {
					t.Error("active command disconnected")
				}
			}()
			out, err := remote.Call(task, node.Request{Op: "shell", Shell: &shell.Spec{Command: "fixture", Timeout: limit}}, nil)
			stop()
			want := "start-finish"
			if i == 1 {
				want = "start"
			}
			if err != nil || out.Shell == nil || out.Shell.Output != want || out.Shell.TimedOut != (i == 1) || calls.Load() != int32(i+1) || time.Since(start) != min(35*time.Minute, limit) {
				t.Fatalf("command %v after %v: %+v %v", limit, time.Since(start), out.Shell, err)
			}
		}
	})
}
