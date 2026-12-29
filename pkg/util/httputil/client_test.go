package httputil

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestConnectBudget(t *testing.T) {
	fixture := httptest.NewTLSServer(nil)
	fixture.Close()
	roots := x509.NewCertPool()
	roots.AddCert(fixture.Certificate())
	for _, scheme := range []string{"http", "https"} {
		proxy, _ := url.Parse(scheme + "://user:pass@proxy.example.com")
		for _, limit := range []time.Duration{90 * time.Second, 30 * time.Second, 0} {
			t.Run(fmt.Sprint(scheme, "/", limit), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					var connects atomic.Int32
					ctx, cancel := context.WithCancel(WithProxyTrace(t.Context(), func() { connects.Add(1) }))
					defer cancel()
					srv, cli := net.Pipe()
					defer cli.Close()
					tr := NewTransport()
					tr.Proxy = http.ProxyURL(proxy)
					tr.TLSClientConfig = &tls.Config{RootCAs: roots}
					tr.DialContext = func(_ context.Context, _, addr string) (net.Conn, error) {
						port := "80"
						if scheme == "https" {
							port = "443"
						}
						if addr != "proxy.example.com:"+port {
							t.Errorf("unexpected dial to %s", addr)
						}
						return cli, nil
					}
					c := &http.Client{Transport: Wrap(tr), Timeout: limit}
					defer c.CloseIdleConnections()
					done := make(chan struct{})
					defer func() { _ = cli.Close(); <-done }()
					go func() {
						defer close(done)
						defer srv.Close()
						wire := srv
						if scheme == "https" {
							wire = tls.Server(wire, fixture.TLS)
						}
						req, err := http.ReadRequest(bufio.NewReader(wire))
						if err != nil {
							t.Errorf("proxy: %v", err)
							return
						}
						if req.Method != "CONNECT" || req.Host != "example.com:443" || req.Header.Get("Proxy-Authorization") != "Basic dXNlcjpwYXNz" {
							t.Errorf("CONNECT: %+v", req)
						}
						if limit == 0 {
							cancel()
						}
						if limit < 65*time.Second {
							_, err := wire.Read(make([]byte, 1))
							if !errors.Is(err, io.EOF) {
								t.Errorf("proxy client did not close: %v", err)
							}
							return
						}
						time.Sleep(65 * time.Second)
						if _, err = io.WriteString(wire, "HTTP/1.1 200 OK\r\n\r\n"); err != nil {
							return
						}
						target := tls.Server(wire, fixture.TLS)
						rd := bufio.NewReader(target)
						for range 2 {
							req, err = http.ReadRequest(rd)
							if err != nil {
								t.Errorf("target read: %v", err)
								return
							}
							if req.Method != "GET" || req.Host != "example.com" || req.Header.Get("Proxy-Authorization") != "" {
								t.Errorf("target: %+v", req)
							}
							if _, err = io.WriteString(target, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"); err != nil {
								t.Errorf("target write: %v", err)
								return
							}
						}
					}()
					start := time.Now()
					for range 2 {
						req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com", nil)
						resp, err := c.Do(req)
						if limit < 65*time.Second {
							want := context.DeadlineExceeded
							if limit == 0 {
								want = context.Canceled
							}
							if !errors.Is(err, want) || time.Since(start) != limit {
								t.Fatalf("after %v: %v", time.Since(start), err)
							}
							break
						}
						if err != nil {
							t.Fatalf("after %v: %v", time.Since(start), err)
						}
						b, err := io.ReadAll(resp.Body)
						resp.Body.Close()
						if string(b) != "ok" || err != nil || time.Since(start) != 65*time.Second {
							t.Fatalf("after %v: body %q, %v", time.Since(start), b, err)
						}
					}
					synctest.Wait()
					if connects.Load() != 1 {
						t.Fatalf("traced CONNECT %d times", connects.Load())
					}
					select {
					case <-done:
					default:
						t.Fatal("proxy still waiting after request finished")
					}
				})
			})
		}
	}
}

func TestDirectSetupBudget(t *testing.T) {
	fixture := httptest.NewTLSServer(nil)
	fixture.Close()
	roots := x509.NewCertPool()
	roots.AddCert(fixture.Certificate())
	for _, stage := range []string{"dial", "TLS", "headers"} {
		for _, limit := range []time.Duration{90 * time.Second, 3 * time.Second} {
			t.Run(fmt.Sprint(stage, "/", limit), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					srv, cli := net.Pipe()
					done := make(chan struct{})
					tr := NewTransport()
					tr.TLSClientConfig = &tls.Config{RootCAs: roots}
					tr.Proxy = nil
					tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
						if stage == "dial" {
							select {
							case <-ctx.Done():
								close(done)
								srv.Close()
								cli.Close()
								return nil, ctx.Err()
							case <-time.After(50 * time.Second):
							}
						}
						go func() {
							defer close(done)
							defer srv.Close()
							if stage == "TLS" {
								time.Sleep(50 * time.Second)
							}
							conn := tls.Server(srv, fixture.TLS)
							req, err := http.ReadRequest(bufio.NewReader(conn))
							if err != nil {
								return
							}
							req.Body.Close()
							if stage == "headers" {
								// Read any TLS close_notify while the HTTP response is delayed.
								go func() { _, _ = io.Copy(io.Discard, conn) }()
								time.Sleep(50 * time.Second)
							}
							_, _ = io.WriteString(conn, "HTTP/1.1 204 No Content\r\n\r\n")
						}()
						return cli, nil
					}
					client := &http.Client{Transport: Wrap(tr), Timeout: limit}
					defer client.CloseIdleConnections()
					defer func() { _ = cli.Close(); <-done }()
					start := time.Now()
					req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.com", nil)
					res, err := client.Do(req)
					if err == nil {
						res.Body.Close()
					}
					if time.Since(start) != min(limit, 50*time.Second) {
						t.Fatalf("after %v: %v", time.Since(start), err)
					}
					if limit > 50*time.Second && err != nil || limit < 50*time.Second && !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("deadline: %v", err)
					}
				})
			})
		}
	}
}

func TestProxiedHTTP2AndBypass(t *testing.T) {
	target := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 || r.Header.Get("Proxy-Authorization") != "" {
			t.Errorf("target: %s %+v", r.Proto, r.Header)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	target.EnableHTTP2 = true
	target.StartTLS()
	defer target.Close()
	var tunnels atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != target.Listener.Addr().String() || r.Header.Get("X-Trace") != "test" {
			t.Errorf("CONNECT %s %s", r.Method, r.Host)
			return
		}
		dst, err := new(net.Dialer).DialContext(r.Context(), "tcp", r.Host)
		if err != nil {
			t.Error(err)
			return
		}
		defer dst.Close()
		client, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer client.Close()
		tunnels.Add(1)
		_, _ = io.WriteString(client, "HTTP/1.1 200 OK\r\n\r\n")
		go func() { _, _ = io.Copy(dst, client); _ = dst.Close() }()
		_, _ = io.Copy(client, dst)
	}))
	defer proxy.Close()
	tr := NewTransport()
	tr.TLSClientConfig = target.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tr.Proxy = func(r *http.Request) (*url.URL, error) {
		if r.URL.Path == "/direct" {
			return nil, nil
		}
		return url.Parse(proxy.URL)
	}
	tr.GetProxyConnectHeader = func(context.Context, *url.URL, string) (http.Header, error) {
		return http.Header{"X-Trace": {"test"}}, nil
	}
	client := &http.Client{Transport: Wrap(tr)}
	defer client.CloseIdleConnections()
	for _, path := range []string{"/direct", "/proxied", "/proxied"} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, target.URL+path, nil)
		res, err := client.Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		res.Body.Close()
		cancel()
		if res.ProtoMajor != 2 || res.StatusCode != 204 {
			t.Fatalf("%s: %s %s", path, res.Proto, res.Status)
		}
	}
	if tunnels.Load() != 1 {
		t.Fatalf("created %d tunnels", tunnels.Load())
	}
}
