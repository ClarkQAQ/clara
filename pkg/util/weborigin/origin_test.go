package weborigin

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFromRequest(t *testing.T) {
	for _, test := range []struct {
		name, host, want string
		tls              bool
		forwarded        []string
	}{
		{name: "localhost", host: "localhost:5173", want: "http://localhost:5173"},
		{name: "loopback", host: "127.0.0.1:8080", want: "http://127.0.0.1:8080"},
		{name: "direct TLS", host: "Clara.Example:443", tls: true, forwarded: []string{"http"}, want: "https://clara.example"},
		{name: "proxied TLS", host: "clara.example:8443", forwarded: []string{"https"}, want: "https://clara.example:8443"},
		{name: "IDNA", host: "\u4f8b\u5b50.example", tls: true, want: "https://xn--fsqu00a.example"},
		{name: "IPv6", host: "[2001:0DB8:0:0:0:0:0:1]:8443", tls: true, want: "https://[2001:db8::1]:8443"},
		{name: "mapped IPv6", host: "[::ffff:127.0.0.1]", tls: true, want: "https://[::ffff:7f00:1]"},
		{name: "remote HTTP", host: "clara.example"},
		{name: "ambiguous forwarding", host: "clara.example", forwarded: []string{"http", "https"}},
		{name: "forwarded list", host: "clara.example", forwarded: []string{"https, http"}},
		{name: "userinfo", host: "clara.example@other.example", tls: true},
		{name: "path", host: "clara.example/other", tls: true},
		{name: "query", host: "clara.example?", tls: true},
		{name: "bad port", host: "clara.example:65536", tls: true},
		{name: "empty port", host: "clara.example:", tls: true},
		{name: "missing hostname", host: ":443", tls: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			request.Host = test.host
			request.Header.Set("X-Forwarded-Host", "other.example")
			request.Header.Set("Forwarded", "proto=https;host=other.example")
			for _, value := range test.forwarded {
				request.Header.Add("X-Forwarded-Proto", value)
			}
			if test.tls {
				request.TLS = &tls.ConnectionState{}
			}
			got := FromRequest(request)
			if got != test.want || (Parse(got) != nil) != (test.want != "") {
				t.Fatalf("origin = %q, want %q", got, test.want)
			}
		})
	}
}
