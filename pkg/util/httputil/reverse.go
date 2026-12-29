package httputil

import (
	"context"
	"net"
	"net/http"
)

type reverseListener struct {
	conn     net.Conn
	done     <-chan struct{}
	accepted bool
}

func (l *reverseListener) Addr() net.Addr { return l.conn.LocalAddr() }
func (l *reverseListener) Close() error   { return l.conn.Close() }
func (l *reverseListener) Accept() (net.Conn, error) {
	if !l.accepted {
		l.accepted = true
		return l.conn, nil
	}
	<-l.done
	return nil, net.ErrClosed
}

// ServeReverseHTTP2 serves requests over one caller-initiated, already connected
// socket. It closes the socket on cancellation and returns after disconnect.
func ServeReverseHTTP2(ctx context.Context, conn net.Conn, h http.Handler, config *http.HTTP2Config) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	server := http.Server{Handler: h, Protocols: h2c(), HTTP2: config,
		BaseContext: func(net.Listener) context.Context { return ctx },
		ConnState: func(_ net.Conn, state http.ConnState) {
			if state == http.StateClosed {
				cancel()
			}
		},
	}
	_ = server.Serve(&reverseListener{conn: conn, done: ctx.Done()})
}

func h2c() *http.Protocols {
	protocols := &http.Protocols{}
	protocols.SetUnencryptedHTTP2(true)
	return protocols
}

// ReverseHTTP2Client initiates HTTP/2 on an accepted connection to a reverse
// server. The caller closes the returned client when done.
func ReverseHTTP2Client(ctx context.Context, conn net.Conn, address string, config *http.HTTP2Config) (*http.ClientConn, error) {
	transport := http.Transport{
		Protocols:   h2c(),
		HTTP2:       config,
		DialContext: func(context.Context, string, string) (net.Conn, error) { return conn, nil },
	}
	return transport.NewClientConn(ctx, "http", address)
}
