package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/postgresfixture"
)

func TestDeviceGrant(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testDeviceGrant(t, "") })
	t.Run("PostgreSQL", func(t *testing.T) { testDeviceGrant(t, postgresfixture.DSN(t)) })
}

func testDeviceGrant(t *testing.T, dsn string) {
	ctx := t.Context()
	db, err := store.Initialize(ctx, store.Config{DataRoot: t.TempDir(), DatabaseURL: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := Service{DB: db}
	if err := testutil.Account(ctx, db, "user", "user@example.test"); err != nil {
		t.Fatal(err)
	}
	token, err := s.Issue(ctx, "user")
	if err != nil {
		t.Fatal(err)
	}
	browser := "Bearer " + token
	client := SessionClient{ID: testDesktopChallenge, Platform: "darwin", DeviceName: "Mac"}
	start := func() DeviceGrant {
		t.Helper()
		g, err := s.StartDeviceGrant(ctx)
		if err != nil || g.UserCode == "" || g.DeviceCode == "" || g.Lifetime <= 0 {
			t.Fatalf("device grant: %v", err)
		}
		return g
	}
	check := func(g DeviceGrant, want error) {
		t.Helper()
		if tok, err := s.ExchangeDeviceGrant(ctx, g.DeviceCode, client); !errors.Is(err, want) || tok != "" {
			t.Fatalf("expected %v, got %v", want, err)
		}
	}
	g := start()
	check(g, ErrDevicePending)
	if err := s.DecideDeviceGrant(ctx, "", g.UserCode, true); !errors.Is(err, ErrCredentials) {
		t.Fatal(err)
	}
	if err := s.DecideDeviceGrant(ctx, browser, "no-code", true); !errors.Is(err, ErrDeviceExpired) {
		t.Fatal(err)
	}
	if err := s.DecideDeviceGrant(ctx, browser, g.UserCode, false); err != nil {
		t.Fatal(err)
	}
	check(g, ErrDeviceDenied)
	if err := s.DecideDeviceGrant(ctx, browser, g.UserCode, true); !errors.Is(err, ErrDeviceExpired) {
		t.Fatal(err)
	}

	g = start()
	id := digest(g.DeviceCode)
	if err := db.DesktopDeviceGrant.UpdateOneID(id).SetExpiresAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DecideDeviceGrant(ctx, browser, g.UserCode, true); !errors.Is(err, ErrDeviceExpired) {
		t.Fatal(err)
	}
	check(g, ErrDeviceExpired)
	if err := s.PruneCredentials(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if n, err := db.DesktopDeviceGrant.Query().Count(ctx); err != nil || n != 1 {
		t.Fatalf("prune: %v %v", n, err)
	}

	g = start()
	if err := s.DecideDeviceGrant(ctx, browser, strings.ToLower(strings.ReplaceAll(g.UserCode, "-", "")), true); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() {
			tok, err := s.ExchangeDeviceGrant(ctx, g.DeviceCode, client)
			if err == nil {
				login, e := s.DesktopSession(ctx, "Bearer "+tok)
				if e != nil || login.AccountID != "user" || login.Platform != "macos" || login.ClientID != client.ID {
					err = errors.New("wrong desktop session")
				}
			}
			results <- err
		}()
	}
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, ErrDeviceExpired) {
		t.Fatalf("concurrent exchanges: %v, %v", a, b)
	}
	check(g, ErrDeviceExpired)
}
