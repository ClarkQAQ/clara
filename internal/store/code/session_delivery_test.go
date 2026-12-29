package code

import (
	"context"
	"errors"
	"strings"
	"testing"

	"clara/pkg/core"
	"clara/pkg/util/errs"
	"clara/pkg/util/filelock"
	"clara/pkg/util/id"
)

func TestSessionDeliveryRecovery(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	target, source := id.New("session"), id.New("session")
	s := New(home, Meta{Project: "/test", Cwd: "/test"})
	if err := s.Save(ctx, core.State{ID: target, Revision: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenTarget(ctx, home, target); !errors.Is(err, filelock.ErrBusy) {
		t.Fatalf("target lock: %v", err)
	}
	post := func(key string) *Delivery {
		t.Helper()
		d, err := PostSession(ctx, home, source, target, key, "send", []byte(`{"text":"hello"}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { d.Close() })
		return d
	}
	first, second := post("first"), post("second")
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := second.Receipt(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait: %v", err)
	}
	if row, err := s.ClaimSessionRequest(ctx); err != nil || row.RequestID != "first" {
		t.Fatalf("claim: %v %+v", err, row)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := OpenTarget(ctx, home, target)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	row, err := s.ClaimSessionRequest(ctx)
	if err != nil || row.RequestID != "second" {
		t.Fatalf("replayed previous claim: %v %+v", err, row)
	}
	if _, done, err := first.Receipt(ctx); !done || err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("uncertain receipt: %v %v", done, err)
	}
	if err := s.CompleteSessionRequest(ctx, row.ID, map[string]string{"status": "started"}, nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*Delivery{second, post("second")} {
		if out, done, err := d.Receipt(ctx); err != nil || !done || string(out) != `{"status":"started"}` {
			t.Fatalf("receipt: %s %v %v", out, done, err)
		}
	}
	if _, err := PostSession(ctx, home, source, target, "second", "send", []byte(`{"text":"other"}`)); !errors.Is(err, errs.ErrConflict) {
		t.Fatalf("accepted modified request: %v", err)
	}
	if row, err := s.ClaimSessionRequest(ctx); err != nil || row != nil {
		t.Fatalf("duplicate request: %v %+v", err, row)
	}
}
