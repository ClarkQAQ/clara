package sshclient

import (
	"context"
	"crypto/ed25519"
	"errors"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestEndpointRekeysAfterSetupEnds(t *testing.T) {
	publicKey := func(id byte) ssh.PublicKey {
		t.Helper()
		data := make(ed25519.PublicKey, ed25519.PublicKeySize)
		data[0] = id
		key, err := ssh.NewPublicKey(data)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	key := publicKey(1)
	stored := ""
	host := Endpoint{ConnectTimeout: time.Minute, RememberHost: func(ctx context.Context, fingerprint string) error {
		if stored != "" {
			t.Fatal("rekey repeated the initial write")
		}
		stored = fingerprint
		return ctx.Err()
	}}
	ctx, cancel := context.WithCancel(t.Context())
	check := host.HostKeyCallback(ctx)
	err := check("", nil, key)
	cancel()
	if err != nil || stored != ssh.FingerprintSHA256(key) {
		t.Fatalf("initial fingerprint %q: %v", stored, err)
	}
	if err := check("", nil, key); err != nil {
		t.Fatal(err)
	}
	if err := check("", nil, publicKey(2)); err == nil {
		t.Fatal("accepted a changed fingerprint")
	}
	if err := (Endpoint{}).HostKeyCallback(t.Context())("", nil, key); err == nil {
		t.Fatal("missing trust callback")
	}
}

func TestRouteReportsFailedHop(t *testing.T) {
	if _, err := (Route{}).DialContext(t.Context(), "tcp", ""); err == nil {
		t.Fatal("empty route")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	target := Endpoint{Alias: "target", Address: "127.0.0.1:1"}
	jump := Endpoint{Alias: "jump", Address: "127.0.0.1:1"}
	for _, tc := range []struct {
		route        Route
		stage, alias string
	}{
		{Route{target}, "target-auth", "target"},
		{Route{jump, target}, "jump-auth", "jump"},
	} {
		_, err := tc.route.DialContext(ctx, "tcp", target.Address)
		stage, alias := FailureDetails(err)
		if !errors.Is(err, context.Canceled) || stage != tc.stage || alias != tc.alias {
			t.Fatalf("failed hop %s %s: %v", stage, alias, err)
		}
	}
}
