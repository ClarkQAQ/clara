package relay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/observability/cloud"
	"clara/internal/selected/settings/cloud"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestRouteTimeoutInheritance(t *testing.T) {
	s, _ := newTitleRelayTest(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(70 * time.Millisecond):
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_test","object":"response","status":"completed","output":[]}`)
	})
	ctx := t.Context()
	channels, err := s.Channels(ctx)
	if err != nil || len(channels) != 1 {
		t.Fatalf("channels: %v", err)
	}
	channel := channels[0]
	channel.Limits = runtimesettings.ChannelLimits{UpstreamHeaderTimeout: time.Second, UpstreamIdleTimeout: 20 * time.Second}
	if _, err := s.PutChannel(ctx, audit.Actor{}, channel); err != nil {
		t.Fatal(err)
	}
	check := func(status int) {
		t.Helper()
		out := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"fixture","input":"test"}`))
		s.execute(out, r, "fixture", true, nil)
		if out.Code != status {
			t.Fatalf("status %d want %d: %s", out.Code, status, out.Body)
		}
	}
	check(200)
	m, err := s.cachedModel(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	m.Limits.UpstreamHeaderTimeout = 10 * time.Millisecond
	m, err = s.PutModel(ctx, audit.Actor{}, m)
	if err != nil {
		t.Fatal(err)
	}
	check(502)
	m.Limits = runtimesettings.ModelLimits{}
	if _, err := s.PutModel(ctx, audit.Actor{}, m); err != nil {
		t.Fatal(err)
	}
	check(200)
	backups, _ := exportRouting(t, s, true, false)
	if len(backups) != 1 || backups[0].Limits != channel.Limits {
		t.Fatalf("backup channel timeouts: %v", backups)
	}
	restored, _, err := prepareBackupChannel(backups[0])
	if err != nil || restored.Limits != channel.Limits {
		t.Fatalf("restore channel timeouts: %v", err)
	}
	channel.Limits = runtimesettings.ChannelLimits{}
	if _, err := s.PutChannel(ctx, audit.Actor{}, channel); err != nil {
		t.Fatal(err)
	}
	check(200)
	setRelayTimeouts(t, s, time.Second, time.Second)
	check(200)
}

func TestDiscoveryAndAuthorizationUseHTTPTimeout(t *testing.T) {
	s := backupRelay(t, 1, "USD")
	settings, err := runtimesettings.Open(t.Context(), s.DB)
	if err != nil {
		t.Fatal(err)
	}
	s.Auth.Settings = settings
	_, err = settings.Update(t.Context(), audit.Actor{}, settings.Current().Revision, func(v *runtimesettings.Values) error {
		v.Overrides.HTTPTimeout = 5 * time.Millisecond
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"example"}]}`)
	}))
	defer upstream.Close()
	s.codex.authURL = upstream.URL
	channel := Channel{Endpoint: upstream.URL}
	post := func(ctx context.Context) error {
		return s.codexPost(ctx, channel.Limits, "/token", "application/json", http.NoBody, &struct{}{})
	}
	if _, err := s.DiscoverModels(t.Context(), channel); !errors.Is(err, ErrDiscovery) {
		t.Fatalf("short discovery: %v", err)
	}
	if err := post(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("short authorization: %v", err)
	}
	channel.Limits.UpstreamHeaderTimeout = time.Nanosecond
	_, err = settings.Update(t.Context(), audit.Actor{}, settings.Current().Revision, func(v *runtimesettings.Values) error {
		v.Overrides.HTTPTimeout = time.Second
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if ids, err := s.DiscoverModels(t.Context(), channel); err != nil || len(ids) != 1 {
		t.Fatalf("extended discovery: %v %v", ids, err)
	}
	if err := post(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := post(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("caller cancellation: %v", err)
	}
}

func TestCloudModelWait(t *testing.T) {
	testCloudModelWait(t, false)
}

func TestCloudModelWaitAfterHeaders(t *testing.T) {
	testCloudModelWait(t, true)
}

func testCloudModelWait(t *testing.T, earlyHeaders bool) {
	t.Helper()
	delay, short := 120*time.Millisecond, 60*time.Millisecond
	long, ordinary := 10*time.Minute, 30*time.Millisecond
	if os.Getenv("CLARA_TEST_SLOW_MODEL") == "1" {
		delay, short = 70*time.Second, 45*time.Second
		ordinary = 30 * time.Second
		if earlyHeaders {
			short, long = 30*time.Second, 90*time.Second
		}
	}
	var calls atomic.Int32
	s, _ := newTitleRelayTest(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		if earlyHeaders {
			w.(http.Flusher).Flush()
		}
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, `{"id":"chatcmpl_test","object":"chat.completion","model":"fixture","choices":[{"index":0,"message":{"role":"assistant","content":"first attempt"},"finish_reason":"stop"}]}`)
	})
	settings, err := runtimesettings.Open(t.Context(), s.DB)
	if err != nil {
		t.Fatal(err)
	}
	s.Auth.Settings = settings
	if _, err = settings.Update(t.Context(), audit.Actor{}, settings.Current().Revision, func(v *runtimesettings.Values) error {
		v.Overrides.HTTPTimeout = ordinary
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	channels, err := s.Channels(t.Context())
	if err != nil || len(channels) != 1 {
		t.Fatalf("channels: %v", err)
	}
	channel := channels[0]
	channel.Protocols = []string{"completions"}
	channel.Limits.UpstreamIdleTimeout = 20 * time.Millisecond
	var after int64
	for _, wait := range []time.Duration{short, long} {
		channel.Limits.UpstreamHeaderTimeout = wait
		if _, err = s.PutChannel(t.Context(), audit.Actor{}, channel); err != nil {
			t.Fatal(err)
		}
		out := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"fixture","messages":[{"role":"user","content":"probe"}]}`))
		before := calls.Load()
		start := time.Now()
		s.execute(out, r, "fixture", true, nil)
		elapsed := time.Since(start)
		log := nextTitleRelayTestLog(t, s, after)
		after = log.Sequence
		var attempts []requestlog.Attempt
		t.Logf("wait %v, delay %v, elapsed %v, HTTP %d, attempts %s", wait, delay, elapsed, out.Code, log.Attempts)
		if calls.Load()-before != 1 || json.Unmarshal(log.Attempts, &attempts) != nil || len(attempts) != 1 || attempts[0].Protocol != "completions" {
			t.Fatalf("HTTP %d %s, calls %d, attempts %s", out.Code, out.Body, calls.Load()-before, log.Attempts)
		}
		if wait == short {
			assertTitleRelayTestFailure(t, log, http.StatusBadGateway, "upstream_timeout")
			if out.Code != 502 || elapsed < short || !strings.Contains(string(log.Attempts), "first output timed out after "+short.String()) {
				t.Fatalf("short wait: %s (%s)", out.Body, log.Attempts)
			}
		} else if out.Code != 200 || elapsed < delay || !strings.Contains(out.Body.String(), "first attempt") || log.State != "succeeded" || len(attempts[0].Errors) != 0 {
			t.Fatalf("long wait: %s (%s)", out.Body, log.Attempts)
		}
	}
}

func TestModelWaitIgnoresEmptyEvents(t *testing.T) {
	for _, phase := range []string{"first output", "output idle"} {
		t.Run(phase, func(t *testing.T) {
			var calls atomic.Int32
			service, _ := newTitleRelayTest(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				if phase == "output idle" {
					io.WriteString(w, "data: {\"type\":\"response.reasoning_text.delta\",\"delta\":\"thinking\"}\n\n")
				}
				for {
					io.WriteString(w, ":ping\n\ndata:\n\ndata: {}\n\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"\"}\n\n")
					w.(http.Flusher).Flush()
					select {
					case <-r.Context().Done():
						return
					case <-time.After(10 * time.Millisecond):
					}
				}
			})
			setRelayTimeouts(t, service, 100*time.Millisecond, 75*time.Millisecond)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			out := desktopResponses(ctx, service, `{"model":"fixture","input":"test","stream":true}`)
			entry := nextTitleRelayTestLog(t, service, 0)
			assertTitleRelayTestFailure(t, entry, 502, "upstream_timeout")
			if calls.Load() != 1 || !strings.Contains(string(entry.Attempts), "Model "+phase+" timed out") || !strings.Contains(out.Body.String(), "provider") {
				t.Fatalf("wrong timeout %s %s", entry.Attempts, out.Body)
			}
		})
	}
}

func TestWebSocketReclaimsOnlyIdleConnections(t *testing.T) {
	const idle = 100 * time.Millisecond
	var calls atomic.Int32
	service, token := codexGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("unexpected HTTP fallback")
			w.WriteHeader(400)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		if _, _, err = conn.Read(r.Context()); err != nil {
			t.Error(err)
			return
		}
		calls.Add(1)
		if err = conn.Write(r.Context(), websocket.MessageText, []byte("{}")); err != nil {
			t.Error(err)
			return
		}
		time.Sleep(2 * idle)
		for _, event := range []string{
			`{"type":"response.created","response":{"id":"r"}}`,
			`{"type":"response.output_text.delta","delta":"ok"}`,
			`{"type":"response.completed","response":{"id":"r","status":"completed","output":[]}}`,
		} {
			if err = conn.Write(r.Context(), websocket.MessageText, []byte(event)); err != nil {
				t.Error(err)
				return
			}
			time.Sleep(idle / 4)
		}
	})
	settings, err := runtimesettings.Open(t.Context(), service.DB)
	if err != nil {
		t.Fatal(err)
	}
	service.Auth.Settings = settings
	_, err = settings.Update(t.Context(), audit.Actor{}, settings.Current().Revision, func(v *runtimesettings.Values) error { v.Overrides.ResponsesSocketTimeout = idle; return nil })
	if err != nil {
		t.Fatal(err)
	}
	m, err := service.cachedModel(t.Context(), "coding")
	if err != nil {
		t.Fatal(err)
	}
	m.Limits.UpstreamHeaderTimeout = time.Second
	m.Limits.UpstreamIdleTimeout = idle
	if _, err = service.PutModel(t.Context(), audit.Actor{}, m); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(service)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, server.URL+"/v1/responses", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	time.Sleep(idle / 2)
	if err = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"response.create","model":"coding","input":"hi"}`)); err != nil {
		t.Fatal(err)
	}
	var completed bool
	for {
		var frame struct {
			Type  string
			Error struct{ Code string }
		}
		if err = wsjson.Read(ctx, conn, &frame); err != nil {
			t.Fatal(err)
		}
		if frame.Type == "response.completed" {
			completed = true
		}
		if frame.Type == "error" {
			if !completed || frame.Error.Code != "websocket_connection_limit_reached" || calls.Load() != 1 {
				t.Fatalf("completed %v, calls %d, error %+v", completed, calls.Load(), frame)
			}
			break
		}
	}
}
