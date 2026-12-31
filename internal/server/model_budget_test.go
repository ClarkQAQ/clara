package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/devices/code"
	"clara/internal/selected/models/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/selected/settings/code"
	"clara/internal/testutil"
	"clara/pkg/model"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/klauspost/compress/zstd"
)

func TestModelRequestBudgetAcrossTransports(t *testing.T) {
	limit := 64 << 10
	if os.Getenv("CLARA_TEST_LARGE_MODEL") == "1" {
		limit += 32 << 20
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	db, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	app, handler := setupBackupServer(t, db, 1)
	account, browser := registerBackupAccount(t, app, "budget@models.test")
	actor := audit.Actor{Identity: account.ID}
	token := desktopModelLogin(t, app, browser)
	key, _, err := app.Auth.RotateKey(ctx, actor)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var upstreamBytes atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		size, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			t.Error(err)
		}
		upstreamBytes.Store(size)
		const response = `{"id":"resp_budget","object":"response","model":"fixture","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"complete"}]}]}`
		if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":%s}\n\n", response)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, response)
	}))
	defer upstream.Close()
	channel, err := app.Relay.PutChannel(ctx, actor, relay.Channel{Name: "fixture", Endpoint: upstream.URL,
		Enabled: true, Protocols: []string{"responses"}, Models: []string{"fixture"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = app.Relay.PutModel(ctx, actor, relay.Model{ID: "fixture", APIEnabled: true, InternalEnabled: true,
		Candidates: []relay.Candidate{{ChannelID: channel.ID, Model: "fixture"}}}); err != nil {
		t.Fatal(err)
	}
	setLimit := func(n int) {
		t.Helper()
		settings := app.Auth.Settings
		if _, err := settings.Update(ctx, actor, settings.Current().Revision, func(v *runtimesettings.Values) error {
			v.Overrides.ModelRequestBytes = n
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	setLimit(limit)
	site := httptest.NewServer(handler)
	defer site.Close()
	frame := []byte(`{"type":"response.create","model":"fixture","input":"hello"}`)
	frame = append(frame, bytes.Repeat([]byte(" "), limit-len(frame))...)
	for _, encoding := range []string{"", "zstd"} {
		for _, size := range []int{limit, limit + 1} {
			raw := frame
			if size > limit {
				raw = append(raw, ' ')
			}
			if encoding != "" {
				encoder, err := zstd.NewWriter(nil)
				if err != nil {
					t.Fatal(err)
				}
				raw = encoder.EncodeAll(raw, nil)
				encoder.Close()
			}
			before := calls.Load()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, site.URL+"/api/v1/responses", bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+key)
			req.Header.Set("Content-Type", "application/json")
			if encoding != "" {
				req.Header.Set("Content-Encoding", encoding)
			}
			resp, err := site.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			t.Logf("HTTP encoding %q, wire %d bytes, decoded %d, status %d", encoding, len(raw), size, resp.StatusCode)
			if err != nil || size == limit && (resp.StatusCode != 200 || calls.Load() != before+1) ||
				size > limit && (resp.StatusCode != 413 || calls.Load() != before || !bytes.Contains(body, []byte("request_too_large"))) {
				t.Fatalf("HTTP %d, %s, %v", resp.StatusCode, body, err)
			}
		}
	}
	conn, hand, err := websocket.Dial(ctx, site.URL+"/api/v1/responses", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + key}, "Accept": {"text/event-stream"}},
	})
	if hand != nil && hand.Body != nil {
		hand.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	for _, budget := range []int{limit, limit - 1} {
		setLimit(budget)
		before := calls.Load()
		if err := conn.Write(ctx, websocket.MessageText, frame); err != nil {
			t.Fatal(err)
		}
		var reply struct {
			Type   string
			Status int
			Error  struct{ Code string }
		}
		if err := wsjson.Read(ctx, conn, &reply); err != nil {
			t.Fatal(err)
		}
		t.Logf("WS %d bytes, limit %d, reply %+v", len(frame), budget, reply)
		if budget == limit && (reply.Type != "response.completed" || calls.Load() != before+1) ||
			budget < limit && (reply.Status != 413 || reply.Error.Code != "request_too_large" || calls.Load() != before) {
			t.Fatalf("WS %d: %+v", budget, reply)
		}
	}
	home := t.TempDir()
	session, err := json.Marshal(deviceagent.Session{Account: account.ID, Device: "test", Token: token, Instance: site.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "cloud.json"), session, 0600); err != nil {
		t.Fatal(err)
	}
	code := setting.Config{Home: home}
	call := model.Call{Prompt: []model.Message{model.NewUserMessage(strings.Repeat("x", limit-1024))}}
	for _, budget := range []int{limit, limit - 2048} {
		setLimit(budget)
		code, err = code.RefreshCloud(ctx)
		if err != nil || code.CloudError != nil || code.ImagesFor("fixture").RequestBytes != budget {
			t.Fatalf("model budget %d: %+v, %v, %v", budget, code.ImagesFor("fixture"), err, code.CloudError)
		}
		factory, err := code.Factory()
		if err != nil {
			t.Fatal(err)
		}
		lm, err := factory(ctx, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		before := calls.Load()
		result, err := lm.Generate(ctx, call)
		t.Logf("Code, limit %d, upstream calls %d, last upstream bytes %d, err %v", budget, calls.Load()-before, upstreamBytes.Load(), err)
		if budget == limit {
			if err != nil || result == nil || result.Content.Text() != "complete" || calls.Load() != before+1 || upstreamBytes.Load() < int64(limit-1024) {
				t.Fatalf("Code request %v, %v", result, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d bytes", budget)) || calls.Load() != before {
			t.Fatalf("Code rejection: %v", err)
		}
	}
}
