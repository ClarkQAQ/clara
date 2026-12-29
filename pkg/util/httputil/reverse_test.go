package httputil

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestReverseHTTP2(t *testing.T) {
	for _, end := range []string{"cancel", "disconnect"} {
		t.Run(end, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", l.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			accepted, err := l.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer accepted.Close()
			stopCtx, stop := context.WithCancel(ctx)
			defer stop()
			done := make(chan struct{})
			go func() {
				defer close(done)
				ServeReverseHTTP2(stopCtx, conn, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					_, _ = io.WriteString(w, req.URL.Path)
				}), nil)
			}()
			client, err := ReverseHTTP2Client(ctx, accepted, "node:80", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			for _, path := range []string{"/a", "/b"} {
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://node"+path, nil)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := client.RoundTrip(req)
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				if err != nil || resp.ProtoMajor != 2 || string(data) != path {
					t.Fatalf("%s %q: %v", resp.Proto, data, err)
				}
			}
			if end == "cancel" {
				stop()
			} else {
				client.Close()
			}
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}
