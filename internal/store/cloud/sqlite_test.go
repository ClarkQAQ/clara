package cloud

import (
	"context"
	"database/sql"
	"math"
	"testing"
	"time"
)

func connect(root, databaseURL string, initialize bool) (string, *sql.DB, error) {
	return new(Store).connect(root, databaseURL, initialize)
}

func TestSQLiteBusyTimeoutAppliesAcrossPool(t *testing.T) {
	ctx := t.Context()
	store := new(Store)
	_, pool, err := store.connect(t.TempDir(), "", true)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxIdleConns(4)
	checkout := func() *sql.Conn {
		t.Helper()
		conn, err := pool.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return conn
	}
	check := func(conn *sql.Conn, want time.Duration) {
		t.Helper()
		var actual int64
		if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&actual); err != nil || actual != want.Milliseconds() {
			t.Fatalf("busy_timeout = %d, %v, want %d", actual, err, want.Milliseconds())
		}
	}

	first, second := checkout(), checkout()
	check(first, DefaultSQLiteBusyTimeout)
	check(second, DefaultSQLiteBusyTimeout)
	_ = second.Close()
	store.SetSQLiteBusyTimeout(1, 6700*time.Millisecond)
	store.SetSQLiteBusyTimeout(0, time.Second)
	check(first, DefaultSQLiteBusyTimeout)
	reused, fresh := checkout(), checkout()
	check(reused, 6700*time.Millisecond)
	check(fresh, 6700*time.Millisecond)
	for _, c := range []*sql.Conn{first, reused, fresh} {
		_ = c.Close()
	}

	for i, timeout := range []time.Duration{6700 * time.Millisecond, time.Millisecond, math.MaxInt32 * time.Millisecond, DefaultSQLiteBusyTimeout} {
		store.SetSQLiteBusyTimeout(int64(i+2), timeout)
		conns := []*sql.Conn{checkout(), checkout(), checkout(), checkout()}
		for _, c := range conns {
			check(c, timeout)
			_ = c.Close()
		}
	}
}

func TestSQLiteBusyTimeoutControlsLockWait(t *testing.T) {
	store := new(Store)
	_, pool, err := store.connect(t.TempDir(), "", true)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	store.SetSQLiteBusyTimeout(0, 35*time.Millisecond)
	if other, err := pool.BeginTx(ctx, nil); err == nil {
		_ = other.Rollback()
		t.Fatal("acquired a second write lock")
	} else if ctx.Err() != nil {
		t.Fatalf("caller expired before SQLite lock timeout: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	next, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = next.Rollback()
}
