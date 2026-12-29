// Package weborigin normalizes browser-facing HTTPS and local development origins.
package weborigin

import (
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

// FromRequest returns the browser-facing origin. A TLS-terminating proxy
// preserves Host and overwrites X-Forwarded-Proto with the external scheme.
func FromRequest(r *http.Request) string {
	scheme := "http"
	forwarded := r.Header.Values("X-Forwarded-Proto")
	if r.TLS != nil || (len(forwarded) == 1 && strings.EqualFold(forwarded[0], "https")) {
		scheme = "https"
	}
	origin := normalize(scheme, r.Host)
	if origin == nil {
		return ""
	}
	return origin.String()
}

// Parse accepts a canonical origin as returned by FromRequest.
func Parse(origin string) *url.URL {
	scheme, authority, ok := strings.Cut(origin, "://")
	if !ok {
		return nil
	}
	base := normalize(scheme, authority)
	if base == nil || base.String() != origin {
		return nil
	}
	return base
}

func normalize(scheme, authority string) *url.URL {
	if scheme != "http" && scheme != "https" {
		return nil
	}
	if authority == "" || strings.ContainsAny(authority, "/\\?#@%,") || strings.HasSuffix(authority, ":") {
		return nil
	}
	base, err := url.Parse(scheme + "://" + authority)
	if err != nil {
		return nil
	}
	host := strings.ToLower(base.Hostname())
	if strings.HasPrefix(authority, "[") {
		address, err := netip.ParseAddr(host)
		if err != nil || !address.Is6() {
			return nil
		}
		host = address.String()
		if address.Is4In6() {
			// Browser origins serialize IPv4-mapped addresses as IPv6 groups.
			ipv4 := address.As4()
			host = fmt.Sprintf("::ffff:%x:%x", binary.BigEndian.Uint16(ipv4[:2]), binary.BigEndian.Uint16(ipv4[2:]))
		}
	} else {
		host, err = idna.Lookup.ToASCII(host)
		if err != nil || host == "" {
			return nil
		}
	}
	if scheme == "http" && host != "localhost" && host != "127.0.0.1" {
		return nil
	}
	authority = host
	if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	}
	if rawPort := base.Port(); rawPort != "" {
		port, err := strconv.ParseUint(rawPort, 10, 16)
		if err != nil || port == 0 {
			return nil
		}
		defaultPort := scheme == "https" && port == 443 || scheme == "http" && port == 80
		if !defaultPort {
			authority = net.JoinHostPort(host, strconv.FormatUint(port, 10))
		}
	}
	base.Host = authority
	return base
}
