package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/testutil"
)

type readDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline, last time.Time
}

func (r *readDeadlineRecorder) SetReadDeadline(t time.Time) error {
	if !t.IsZero() {
		r.last = t
	}
	r.deadline = t
	return nil
}

func TestBodyTimeoutRefresh(t *testing.T) {
	db, err := testutil.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	settings, err := runtimesettings.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	var got time.Time
	h := withBodyTimeout(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := w.(*readDeadlineRecorder)
		if !rec.deadline.IsZero() {
			t.Fatal("server processing has a read deadline")
		}
		if _, err := r.Body.Read(make([]byte, 1)); err != nil {
			t.Fatal(err)
		}
		before := rec.last
		if before.IsZero() || !rec.deadline.IsZero() {
			t.Fatal("idle deadline leaked into processing")
		}
		if _, err := r.Body.Read(make([]byte, 1)); err != nil {
			t.Fatal(err)
		}
		got = rec.last
		if !got.After(before) {
			t.Fatal("progress did not renew the read deadline")
		}
	}), settings)
	for _, timeout := range []time.Duration{time.Second, 2 * time.Minute, 0} {
		_, err = settings.Update(t.Context(), audit.Actor{}, settings.Current().Revision, func(next *runtimesettings.Values) error { next.Overrides.HTTPTimeout = timeout; return nil })
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader("upload"))
		out := &readDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		want := timeout
		if want == 0 {
			want = time.Minute
		}
		start := time.Now()
		h.ServeHTTP(out, r)
		if got.Before(start.Add(want)) || got.After(time.Now().Add(want)) || !out.deadline.IsZero() {
			t.Fatalf("deadline %v, expected %s and cleanup", got, want)
		}
	}
}

func TestBodyTimeoutRespectsRoutedRequests(t *testing.T) {
	for _, path := range []string{"/api/desktop/tools", "/api/desktop/responses", "/api/v1/chat/completions", "/api/rpc/cloud.v1.CloudService/RecognizeSpeech"} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader("payload"))
		out := &readDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		withBodyTimeout(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := r.Body.Read(make([]byte, 1)); err != nil {
				t.Fatal(err)
			}
		}), nil).ServeHTTP(out, r)
		if !out.last.IsZero() {
			t.Errorf("ordinary deadline on %s", path)
		}
	}
}
