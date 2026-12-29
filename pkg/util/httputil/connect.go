package httputil

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
)

type proxyTraceKey struct{}

// WithProxyTrace runs start immediately before each HTTPS proxy tunnel request.
func WithProxyTrace(ctx context.Context, start func()) context.Context {
	return context.WithValue(ctx, proxyTraceKey{}, start)
}

type dialFunc func(context.Context, string, string) (net.Conn, error)

// net/http imposes an unconfigurable minute on CONNECT. Establish only that
// tunnel here, then hand the connection back to Transport for the target TLS.
func connect(ctx context.Context, dial dialFunc, tr *http.Transport, proxy *url.URL, target string) (net.Conn, error) {
	port := proxy.Port()
	if port == "" {
		if proxy.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	raw, err := dial(ctx, "tcp", net.JoinHostPort(proxy.Hostname(), port))
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	conn := raw
	if proxy.Scheme == "https" {
		cfg := tr.TLSClientConfig.Clone()
		if cfg == nil {
			cfg = &tls.Config{}
		}
		cfg.ServerName = proxy.Hostname()
		cfg.NextProtos = []string{"http/1.1"}
		secure := tls.Client(raw, cfg)
		conn = secure
		err = secure.HandshakeContext(ctx)
	}
	if err == nil {
		err = exchange(ctx, conn, tr, proxy, target)
	}
	if !stop() || ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = raw.Close()
		return nil, &net.OpError{Op: "proxyconnect", Net: "tcp", Err: err}
	}
	return conn, nil
}

func exchange(ctx context.Context, conn net.Conn, tr *http.Transport, proxy *url.URL, target string) error {
	headers := tr.ProxyConnectHeader
	if tr.GetProxyConnectHeader != nil {
		var err error
		headers, err = tr.GetProxyConnectHeader(ctx, proxy, target)
		if err != nil {
			return err
		}
	}
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target}, Host: target, Header: headers.Clone()}
	if u := proxy.User; u != nil {
		if req.Header == nil {
			req.Header = make(http.Header)
		}
		pass, _ := u.Password()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(u.Username()+":"+pass)))
	}
	if trace, _ := ctx.Value(proxyTraceKey{}).(func()); trace != nil {
		trace()
	}
	if err := req.Write(conn); err != nil {
		return err
	}
	var r io.Reader = conn
	if tr.MaxResponseHeaderBytes > 0 {
		r = io.LimitReader(conn, tr.MaxResponseHeaderBytes)
	}
	// No target TLS bytes can arrive until the client sends its ClientHello.
	resp, err := http.ReadResponse(bufio.NewReader(r), req) //nolint:bodyclose // The connection becomes the tunnel or is closed by connect.
	if err != nil {
		return err
	}
	if tr.OnProxyConnectResponse != nil {
		if err := tr.OnProxyConnectResponse(ctx, proxy, req, resp); err != nil {
			return err
		}
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("proxy CONNECT: %s", resp.Status)
	}
	return nil
}
