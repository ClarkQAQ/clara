// Package httputil provides shared HTTP transport for tool providers.
package httputil

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultTimeout is the initial budget for ordinary requests in Cloud and Code.
const DefaultTimeout = time.Minute

var transport = Wrap(NewTransport())

// NewTransport returns a customizable configuration for Wrap.
func NewTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{}).DialContext
	tr.TLSHandshakeTimeout = 0
	return tr
}

// Transport shares connection pools across clients and request budgets.
func Transport() http.RoundTripper { return transport }

// Client uses the request context alone when timeout is zero.
func Client(timeout time.Duration) *http.Client {
	return &http.Client{Transport: transport, Timeout: timeout}
}

type pools struct {
	config  *http.Transport
	direct  *http.Transport
	mu      sync.Mutex
	tunnels map[string]*http.Transport
}

// Wrap preserves net/http pooling, ALPN and request handling while making
// connection setup follow the request context. Configure tr before wrapping.
func Wrap(tr *http.Transport) http.RoundTripper {
	p := &pools{config: tr, tunnels: make(map[string]*http.Transport)}
	p.direct = p.pool(nil)
	return p
}

// net/http detaches dials from their initiating request. Preserve cancellation
// only through setup, never for the lifetime of a pooled connection.
type setupKey struct{}
type setup struct {
	ctx   context.Context
	proxy *url.URL
	tls   bool
	stop  atomic.Pointer[func() bool]
}

func (p *pools) RoundTrip(req *http.Request) (*http.Response, error) {
	s := &setup{ctx: req.Context(), tls: req.URL.Scheme == "https"}
	if p.config.Proxy != nil {
		proxy, err := p.config.Proxy(req)
		if err != nil {
			if req.Body != nil {
				req.Body.Close()
			}
			return nil, err
		}
		s.proxy = proxy
	}
	tr := p.direct
	if proxy := s.proxy; proxy != nil {
		if s.tls && (proxy.Scheme == "http" || proxy.Scheme == "https") {
			// Different proxies (including credentials) must not share a tunnel.
			key := proxy.String()
			p.mu.Lock()
			tr = p.tunnels[key]
			if tr == nil {
				tr = p.pool(proxy)
				p.tunnels[key] = tr
			}
			p.mu.Unlock()
		}
		s.tls = s.tls || proxy.Scheme == "https"
	}
	ctx := context.WithValue(s.ctx, setupKey{}, s)
	if s.tls {
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{TLSHandshakeDone: func(tls.ConnectionState, error) {
			if stop := s.stop.Swap(nil); stop != nil {
				(*stop)()
			}
		}})
	}
	return tr.RoundTrip(req.WithContext(ctx))
}

func (p *pools) pool(tunnel *url.URL) *http.Transport {
	tr := p.config.Clone()
	tr.Proxy = nil
	if tunnel == nil && p.config.Proxy != nil {
		tr.Proxy = func(req *http.Request) (*url.URL, error) { return req.Context().Value(setupKey{}).(*setup).proxy, nil }
	}
	dial := p.config.DialContext
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		s := ctx.Value(setupKey{}).(*setup)
		init, cancel := context.WithCancel(s.ctx)
		defer cancel()
		stop := context.AfterFunc(ctx, cancel)
		defer stop()
		var conn net.Conn
		var err error
		if tunnel == nil {
			conn, err = dial(init, network, addr)
		} else {
			conn, err = connect(init, dial, p.config, tunnel, addr)
		}
		if err != nil {
			return nil, err
		}
		if s.tls {
			stopClose := context.AfterFunc(s.ctx, func() { _ = conn.Close() })
			s.stop.Store(&stopClose)
		}
		return conn, nil
	}
	return tr
}

func (p *pools) CloseIdleConnections() {
	p.direct.CloseIdleConnections()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, tr := range p.tunnels {
		tr.CloseIdleConnections()
	}
}
