package relay

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara-cloud/internal/audit"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/requestlog"
	"clara-cloud/internal/testutil"
	"github.com/coder/websocket"
)

func assertRequestBody(t *testing.T, logs requestlog.Store, seq int64, direction, state, raw string) {
	t.Helper()
	body, err := logs.Body(context.Background(), seq, direction)
	if err != nil || body.State != state || string(body.Data) != raw {
		t.Fatalf("%s body: state=%q content=%q err=%v, want %q %q", direction, body.State, body.Data, err, state, raw)
	}
}

func waitRequestLog(t *testing.T, ctx context.Context, logs requestlog.Store, match func(requestlog.Entry) bool) requestlog.Entry {
	t.Helper()
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for {
		data, err := logs.Snapshot(wait, requestlog.Filter{}, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range data.Entries {
			if match(item) {
				return item
			}
		}
		select {
		case <-wait.Done():
			t.Fatal("request did not finish")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestSpeedWindowAndMissingTPS(t *testing.T) {
	now := time.Unix(100, 0)
	var window speedWindow
	window.add(now)
	window.add(now.Add(time.Second))
	if rate := window.rate(now.Add(4 * time.Second)); rate != 0.4 {
		t.Errorf("CPS=%v", rate)
	}
	if rate := window.rate(now.Add(5*time.Second - time.Millisecond)); rate != 0.4 {
		t.Errorf("CPS just before first chunk expires=%v", rate)
	}
	if rate := window.rate(now.Add(6 * time.Second)); rate != 0 {
		t.Errorf("idle CPS=%v", rate)
	}
	output := int64(15)
	usage := &requestlog.Usage{Output: &output}
	if rate := outputRate(usage, now, now.Add(3*time.Second)); rate == nil || *rate != 5 {
		t.Errorf("TPS=%v", rate)
	}
	if outputRate(usage, time.Time{}, now) != nil || outputRate(&requestlog.Usage{}, now, now.Add(time.Second)) != nil {
		t.Error("TPS reported with missing telemetry")
	}
}

func TestCapturedTelemetryWithFailoverAndCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	root, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := testutil.Account(ctx, root, "fixture", "fixture@test.local"); err != nil {
		t.Fatal(err)
	}
	if err := root.Account.UpdateOneID("fixture").SetDisplayName("Fixture Name").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	authenticator := auth.Service{DB: root}
	token, _, err := authenticator.RotateKey(ctx, audit.Actor{Identity: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if err := root.RequestSetting.UpdateOneID(1).SetBodyLimitBytes(256).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	service, err := New(root, authenticator, config.Env{SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32))}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	}))
	defer closed.Close()
	limited := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(429)
		_, _ = io.WriteString(w, `{"error":{"code":"rate_limit","message":"quota reached"}}`)
	}))
	defer limited.Close()
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "cancel-this") {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"delivered\"}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		output := "done"
		if strings.Contains(string(raw), "large-output") {
			output = strings.Repeat("x", 300)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"output": output, "model": "target", "status": "completed",
			"usage": map[string]any{"input_tokens": 8, "output_tokens": 4, "input_tokens_details": map[string]int{"cached_tokens": 2}},
		})
	}))
	defer healthy.Close()
	var candidates []Candidate
	key := "telemetry-test-key"
	for i, endpoint := range []string{closed.URL, limited.URL, healthy.URL} {
		channel, err := service.PutChannel(ctx, audit.Actor{}, Channel{
			Name: []string{"closed", "limited", "healthy"}[i], Endpoint: endpoint, Enabled: true,
			Protocols: []string{"responses"}, Models: []string{"target"}, Keys: []Key{{Name: "fixture-key", Enabled: true, Secret: &key}},
		})
		if err != nil {
			t.Fatal(err)
		}
		candidates = append(candidates, Candidate{ChannelID: channel.ID, Model: "target"})
	}
	if _, err := service.PutModel(ctx, audit.Actor{}, Model{ID: "fixture", APIEnabled: true, InternalEnabled: true, Automatic: true, Candidates: candidates}); err != nil {
		t.Fatal(err)
	}
	makeRequest := func(ctx context.Context, raw string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw)).WithContext(ctx)
		r.Header.Set("Authorization", "Bearer "+token)
		return r
	}
	raw := `{"model":"fixture","input":"` + strings.Repeat("x", 256) + `"}`
	out := httptest.NewRecorder()
	service.ServeHTTP(out, makeRequest(ctx, raw))
	item := waitRequestLog(t, ctx, service.logs, func(e requestlog.Entry) bool { return true })
	var attempts []requestlog.Attempt
	if err := json.Unmarshal(item.Attempts, &attempts); err != nil || len(attempts) != 3 {
		t.Fatalf("attempts: %s %v", item.Attempts, err)
	}
	if out.Code != 200 || item.Upstream == nil || item.Upstream.ChannelName != "healthy" || item.AccountName != "Fixture Name" ||
		attempts[0].KeyName != "fixture-key" || len(attempts[0].Errors) != 1 || attempts[0].Errors[0].Code != "upstream_connection_error" ||
		len(attempts[1].Errors) != 1 || attempts[1].Errors[0].Code != "rate_limit" || attempts[1].Errors[0].Message != "quota reached" {
		t.Fatalf("summary: %+v, attempts: %+v, status: %d", item, attempts, out.Code)
	}
	assertRequestBody(t, service.logs, item.Sequence, "input", "too_large", "")
	assertRequestBody(t, service.logs, item.Sequence, "output", "saved", out.Body.String())

	raw = `{"model":"fixture","input":"large-output"}`
	service.ServeHTTP(httptest.NewRecorder(), makeRequest(ctx, raw))
	large := waitRequestLog(t, ctx, service.logs, func(e requestlog.Entry) bool { return e.Sequence > item.Sequence })
	assertRequestBody(t, service.logs, large.Sequence, "input", "saved", raw)
	assertRequestBody(t, service.logs, large.Sequence, "output", "too_large", "")

	requestCtx, stop := context.WithCancel(ctx)
	defer stop()
	writer := &signalingWriter{ResponseRecorder: httptest.NewRecorder(), flushed: make(chan struct{}, 1)}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		service.ServeHTTP(writer, makeRequest(requestCtx, `{"model":"fixture","input":"cancel-this","stream":true}`))
	}()
	select {
	case <-writer.flushed:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for {
		var active bool
		for _, cps := range service.LiveRequestSpeeds() {
			active = active || cps > 0
		}
		if active {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("no CPS for streamed content")
		case <-time.After(time.Millisecond):
		}
	}
	stop()
	<-finished
	canceled := waitRequestLog(t, ctx, service.logs, func(e requestlog.Entry) bool { return e.Sequence > large.Sequence })
	if canceled.State != "canceled" || canceled.TPS != nil || canceled.Upstream != nil || !strings.Contains(writer.Body.String(), "delivered") {
		t.Fatalf("canceled request: %+v", canceled)
	}
	assertRequestBody(t, service.logs, canceled.Sequence, "output", "saved", writer.Body.String())

	server := httptest.NewServer(service)
	defer server.Close()
	socket, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer socket.CloseNow()
	wsInput := `{ "type":"response.create","model":"fixture","input":"cancel-this" }`
	if err := socket.Write(ctx, websocket.MessageText, []byte(wsInput)); err != nil {
		t.Fatal(err)
	}
	_, frame, err := socket.Read(ctx)
	if err != nil || !strings.Contains(string(frame), "delivered") {
		t.Fatalf("socket frame: %s %v", frame, err)
	}
	if err := socket.CloseNow(); err != nil {
		t.Fatal(err)
	}
	wsCanceled := waitRequestLog(t, ctx, service.logs, func(e requestlog.Entry) bool { return e.Sequence > canceled.Sequence })
	if wsCanceled.State != "canceled" {
		t.Fatalf("socket did not record cancellation: %+v", wsCanceled)
	}
	assertRequestBody(t, service.logs, wsCanceled.Sequence, "input", "saved", wsInput)
	assertRequestBody(t, service.logs, wsCanceled.Sequence, "output", "saved", string(frame)+"\n")

	private := httptest.NewRecorder()
	service.execute(private, makeRequest(WithoutRequestBodyLogging(ctx), `{"model":"fixture","input":"temporary transcript"}`), "fixture", true, nil)
	privateLog := waitRequestLog(t, ctx, service.logs, func(e requestlog.Entry) bool { return e.Sequence > wsCanceled.Sequence })
	if private.Code != http.StatusOK || privateLog.Protocol != "agent" || privateLog.State != "succeeded" || len(privateLog.Usage) == 0 {
		t.Fatalf("temporary request lost metadata: status=%d log=%+v", private.Code, privateLog)
	}
	assertRequestBody(t, service.logs, privateLog.Sequence, "input", "unavailable", "")
	assertRequestBody(t, service.logs, privateLog.Sequence, "output", "unavailable", "")
}

type signalingWriter struct {
	*httptest.ResponseRecorder
	flushed chan struct{}
}

func (w *signalingWriter) Flush() {
	w.ResponseRecorder.Flush()
	select {
	case w.flushed <- struct{}{}:
	default:
	}
}
