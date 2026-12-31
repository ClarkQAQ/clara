package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	logrow "clara/ent/cloud/requestlog"
	v1 "clara/internal/rpc/cloud/v1"
	agent "clara/internal/selected/agent/cloud"
	audit "clara/internal/selected/audit/cloud"
	toolchannel "clara/internal/selected/channels/cloud/tools"
	requestlog "clara/internal/selected/observability/cloud"
	runtimesettings "clara/internal/selected/settings/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/toolfixture"
	"clara/pkg/tool/asr"
	"connectrpc.com/connect"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestAudioCPPDiscoveryAndChannels(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"listen","task":"asr","mode":"offline"},{"id":"read + 1","task":"tts","mode":"streaming","loaded":false,"spec":{"ui":{"builtin_voices":["tea"]}},"params":[{"name":"voice_id","values":["tea","rain"]}]}]}`)
		case "/v1/audio/voices":
			if r.URL.Query().Get("model") != "read + 1" {
				t.Error(r.URL)
			}
			io.WriteString(w, `{"voices":["tea","中文.2"]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		app, _ := setupBackupServer(t, db, 1)
		_, admin := registerBackupAccount(t, app, "audio-admin@example.test")
		_, member := registerBackupAccount(t, app, "audio-member@example.test")
		req := &v1.DiscoverAudioModelsRequest{Endpoint: upstream.URL + "/v1/", Kind: "speech", Model: "read + 1"}
		if _, err := app.endpoints().DiscoverAudioModels(ctx, preferenceRequest(req, member)); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatal(err)
		}
		resp, err := app.endpoints().DiscoverAudioModels(ctx, preferenceRequest(req, admin))
		if err != nil {
			t.Fatal(err)
		}
		if len(resp.Msg.Models) != 1 || !resp.Msg.Models[0].Streaming || !slices.Equal(resp.Msg.BuiltinVoices, []string{"rain", "tea"}) || len(resp.Msg.Voices) != 2 {
			t.Fatal(resp.Msg)
		}
		req.Kind = "asr"
		resp, err = app.endpoints().DiscoverAudioModels(ctx, preferenceRequest(req, admin))
		if err != nil || len(resp.Msg.Models) != 1 || resp.Msg.Models[0].Id != "listen" || resp.Msg.Models[0].Streaming {
			t.Fatalf("ASR: %v %v", resp, err)
		}
		ch := &v1.ToolChannel{Name: "audio", Provider: "audiocpp", Kind: "speech", Enabled: true, Endpoint: req.Endpoint,
			Voice: &v1.RuntimeSpeechSettings{Voices: []*v1.RuntimeSpeechVoice{{Id: "tea", Alias: "A", Builtin: true}, {Id: "tea", Alias: "B"}, {Alias: "C"}}, SampleRate: 22050, Channels: 1}}
		put := func() (*connect.Response[v1.PutToolChannelResponse], error) {
			return app.endpoints().PutToolChannel(ctx, preferenceRequest(&v1.PutToolChannelRequest{Channel: ch}, admin))
		}
		if _, err := put(); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("missing model: %v", err)
		}
		ch.Model = req.Model
		save, err := put()
		if err != nil {
			t.Fatal(err)
		}
		ch = save.Msg.Channel
		if ch.Endpoint != upstream.URL || ch.HasSecret || !ch.Voice.Voices[0].Builtin || ch.Model != req.Model || ch.Voice.SampleRate != 22050 {
			t.Fatal(ch)
		}
		ch.Voice.Channels = 0
		if _, err := put(); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("incomplete format: %v", err)
		}
		ch.Voice.SampleRate = 0
		ch.Model = "other"
		if _, err := put(); err != nil {
			t.Fatal(err)
		}
		list, err := app.endpoints().ListToolChannels(ctx, preferenceRequest(&v1.ListToolChannelsRequest{}, admin))
		if err != nil || len(list.Msg.Channels) != 1 || list.Msg.Channels[0].Model != "other" || list.Msg.Channels[0].Voice.SampleRate != 0 {
			t.Fatalf("updated channel %v %v", list, err)
		}
	})
}

func TestAudioCPPLiveDictation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var count atomic.Int32
	var offline atomic.Bool
	canceled := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			if offline.Load() {
				io.WriteString(w, `{"data":[]}`)
				return
			}
			io.WriteString(w, `{"data":[{"task":"asr","mode":"streaming","id":"live"}]}`)
			return
		}
		if r.URL.Path != "/v1/audio/transcriptions/live" || r.URL.Query().Get("model") != "live" || r.URL.Query().Get("sample_rate") != "16000" || r.ProtoMajor != 1 || !slices.Contains(r.TransferEncoding, "chunked") {
			t.Errorf("live request %v", r)
		}
		if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
			t.Error(err)
			return
		}
		n := count.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		head := make([]byte, 2)
		if _, err := io.ReadFull(r.Body, head); err != nil {
			t.Error(err)
			return
		}
		io.WriteString(w, "data: {\"type\":\"transcript.text.partial\",\"text\":\"temp\"}\n\ndata: {\"type\":\"transcript.text.delta\",\"delta\":\"ok\"}\n\n")
		w.(http.Flusher).Flush()
		tail, err := io.ReadAll(r.Body)
		if n == 3 {
			close(canceled)
			return
		}
		if err != nil || n == 1 && !bytes.Equal(append(head, tail...), []byte{1, 2, 3, 4, 5, 6, 7, 8}) || n == 2 && !bytes.Equal(append(head, tail...), []byte{9, 10}) {
			t.Errorf("part %d: %v %v", n, append(head, tail...), err)
		}
		io.WriteString(w, "data: {\"type\":\"transcript.text.done\",\"text\":\"final\"}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()
	fixture := testLibrary(t, 0)
	app := fixture.app
	db := app.Auth.DB
	app.Agents = agent.New(db, app.Blobs, nil, nil, 1, app.Log).Services
	app.Agents.ToolChannels = toolfixture.Enable(t, db, toolchannel.Channel{Kind: "asr", Provider: "audiocpp", Model: "live", Endpoint: upstream.URL, Limits: runtimesettings.ToolLimits{ASRBytes: 8}})
	server := httptest.NewServer(app.Handler(app.Auth.Config))
	defer server.Close()
	dial := func(token string) *websocket.Conn {
		t.Helper()
		//nolint:bodyclose // websocket.Dial owns the handshake body, including on failure.
		conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/asr/live", nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.CloseNow() })
		if err := wsjson.Write(ctx, conn, map[string]string{"token": token}); err != nil {
			t.Fatal(err)
		}
		return conn
	}
	read := func(c *websocket.Conn, kind string) asr.Update {
		t.Helper()
		var msg asr.Update
		if err := wsjson.Read(ctx, c, &msg); err != nil || msg.Type != kind {
			t.Fatalf("want %s, got %+v, %v", kind, msg, err)
		}
		return msg
	}
	if read(dial("invalid"), "error").Reason != "login_required" {
		t.Fatal("unauthenticated")
	}
	conn := dial(fixture.token["one"])
	read(conn, "ready")
	if err := conn.Write(ctx, websocket.MessageBinary, []byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	read(conn, "accepted")
	if read(conn, "partial").Text != "temp" || read(conn, "delta").Text != "ok" {
		t.Fatal("missing preview")
	}
	if err := conn.Write(ctx, websocket.MessageBinary, []byte{3, 4, 5, 6, 7, 8, 9, 10}); err != nil {
		t.Fatal(err)
	}
	if read(conn, "done").Text != "final" {
		t.Fatal("missing final text")
	}
	if err := conn.Write(ctx, websocket.MessageText, []byte("stop")); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"accepted", "partial", "delta", "done", "finish"} {
		read(conn, kind)
	}
	rows, err := db.RequestLog.Query().Where(logrow.KindEQ("asr")).All(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("charges: %v %v", rows, err)
	}
	for _, row := range rows {
		var usage requestlog.Usage
		if json.Unmarshal(row.Usage, &usage) != nil || usage.Quantity == nil || *usage.Quantity != 1 {
			t.Fatalf("wrong duration: %s", row.Usage)
		}
	}
	conn = dial(fixture.token["one"])
	read(conn, "ready")
	if err := conn.Write(ctx, websocket.MessageBinary, []byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	read(conn, "accepted")
	conn.CloseNow()
	select {
	case <-canceled:
	case <-ctx.Done():
		t.Fatal("provider did not cancel")
	}
	offline.Store(true)
	read(dial(fixture.token["one"]), "offline")
	if count.Load() != 3 {
		t.Fatal("unexpected retries")
	}
}

func TestAudioDiscoveryEachRequestHasOwnBudget(t *testing.T) {
	if os.Getenv("CLARA_TEST_SLOW_HTTP") != "1" {
		t.Skip("set CLARA_TEST_SLOW_HTTP=1 for real delayed model and voice responses")
	}
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		app, _ := setupBackupServer(t, db, 1)
		user, token := registerBackupAccount(t, app, "audio-time@example.test")
		setTimeout := func(wait time.Duration) {
			_, err := app.Auth.Settings.Update(ctx, audit.Actor{Identity: user.ID}, app.Auth.Settings.Current().Revision, func(v *runtimesettings.Values) error {
				v.Overrides.HTTPTimeout = wait
				v.Overrides.ToolTimeout = time.Second
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		var models, voices atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/models":
				if models.Add(1) == 1 {
					select {
					case <-r.Context().Done():
						return
					case <-time.After(20 * time.Second):
					}
				}
				io.WriteString(w, `{"data":[{"id":"read","task":"tts","mode":"streaming","spec":{"ui":{"builtin_voices":["tea"]}}}]}`)
			case "/v1/audio/voices":
				voices.Add(1)
				select {
				case <-r.Context().Done():
					return
				case <-time.After(20 * time.Second):
				}
				io.WriteString(w, `{"voices":["rain"]}`)
			default:
				t.Errorf("unexpected discovery %s", r.URL)
			}
		}))
		defer upstream.Close()
		setTimeout(30 * time.Second)
		req := &v1.DiscoverAudioModelsRequest{Endpoint: upstream.URL + "/v1/", Kind: "speech", Model: "read"}
		start := time.Now()
		result, err := app.endpoints().DiscoverAudioModels(ctx, preferenceRequest(req, token))
		if err != nil || !slices.Equal(result.Msg.Voices, []string{"rain"}) || len(result.Msg.Models) != 1 || models.Load() != 1 || voices.Load() != 1 || time.Since(start) < 40*time.Second {
			t.Fatalf("two-step discovery in %v: %+v %v", time.Since(start), result, err)
		}
		setTimeout(time.Second)
		start = time.Now()
		result, err = app.endpoints().DiscoverAudioModels(ctx, preferenceRequest(req, token))
		if err != nil || result.Msg.Warning != "audio_presets_failed" || models.Load() != 2 || voices.Load() != 2 || time.Since(start) >= 20*time.Second {
			t.Fatalf("single-step timeout in %v: %+v %v", time.Since(start), result, err)
		}
	})
}
