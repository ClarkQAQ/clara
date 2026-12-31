package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/selected/audit/cloud"
	"clara/internal/testutil"
	"clara/pkg/model"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"
)

func codexGateway(t *testing.T, handler http.HandlerFunc) (*Service, string) {
	t.Helper()
	s := backupRelay(t, 3, "USD")
	s.Auth.Config = s.Config
	if err := testutil.Account(t.Context(), s.DB, "user", "user@test.local"); err != nil {
		t.Fatal(err)
	}
	token, _, err := s.Auth.RotateKey(t.Context(), audit.Actor{Identity: "user"})
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	s.codex.endpoint = upstream.URL + "/codex"
	grant := CodexAuthorization{AccountID: "workspace", Access: "access", Refresh: "refresh", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}
	channel := BackupChannel{ID: "channel", Kind: ChannelKindCodex, Name: "subscription", Enabled: true, Models: []string{"gpt-5.4"},
		Keys: []BackupKey{{ID: "grant", Name: "Codex", Enabled: true, Codex: &grant}}}
	if err := applyRouting(t, s, []BackupChannel{channel}, nil, false, "USD"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutModel(t.Context(), audit.Actor{}, Model{ID: "coding", InternalEnabled: true, APIEnabled: true, Candidates: []Candidate{{ChannelID: "channel", Model: "gpt-5.4"}}}); err != nil {
		t.Fatal(err)
	}
	return s, token
}

func codexRequest(t *testing.T, s *Service, token, path, input string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(input))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("User-Agent", "downstream-client")
	r.Header.Set("Originator", "downstream")
	s.ServeHTTP(w, r)
	return w
}

func TestCodexUserAgent(t *testing.T) {
	for _, tc := range []struct{ platform, arch, want string }{
		{"darwin", "arm64", "pi/1.12.0 (darwin; bun/1.4.4; arm64)"},
		{"linux", "amd64", "pi/1.12.0 (linux; bun/1.4.4; x64)"},
		{"windows", "amd64", "pi/1.12.0 (win32; bun/1.4.4; x64)"},
	} {
		if got := codexUserAgent(tc.platform, tc.arch); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func checkCodexIdentity(t *testing.T, r *http.Request) {
	t.Helper()
	if r.UserAgent() != codexUserAgent(runtime.GOOS, runtime.GOARCH) || r.Header.Get("Originator") != "pi" {
		t.Errorf("%s %s: unexpected identity %q, %q", r.Method, r.URL.Path, r.UserAgent(), r.Header.Get("Originator"))
	}
	session := r.Header.Get("Session-Id")
	if session != r.Header.Get("X-Client-Request-Id") {
		t.Error("Codex request ID differs from session ID")
	}
	if r.Method == http.MethodGet {
		if parsed, err := uuid.Parse(session); err != nil || parsed.Version() != 7 {
			t.Errorf("expected WebSocket UUIDv7, got %q", session)
		}
	}
}

func TestCodexChannelIdentityOverrides(t *testing.T) {
	s, token := codexGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "custom/1" || r.Header.Get("Originator") != "custom" ||
			r.Header.Get("Session-Id") != "chat-1" || r.Header.Get("X-Client-Request-Id") != "chat-1" ||
			r.Header.Get("Authorization") != "Bearer access" || r.Header.Get("ChatGPT-Account-Id") != "workspace" {
			t.Errorf("unexpected %s channel headers", r.Method)
		}
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusUpgradeRequired)
			return
		}
		writeResponsesFixture(w, "echo")
	})
	channel, _, err := s.channel(t.Context(), s.DB.Client, "channel")
	if err != nil {
		t.Fatal(err)
	}
	channel.Headers = []Header{
		{Name: "user-agent", Value: new("custom/1")}, {Name: "originator", Value: new("custom")},
		{Name: "authorization", Value: new("ignored")}, {Name: "chatgpt-account-id", Value: new("ignored")},
	}
	if _, err := s.PutChannel(t.Context(), audit.Actor{}, channel); err != nil {
		t.Fatal(err)
	}
	w := codexRequest(t, s, token, "/v1/responses", `{"model":"coding","input":"hi","prompt_cache_key":"chat-1"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "echo") {
		t.Fatalf("call failed: %d %s", w.Code, w.Body)
	}
}

func TestCodexGatewaySSEAndAgent(t *testing.T) {
	var sockets, posts atomic.Int64
	s, token := codexGateway(t, func(w http.ResponseWriter, r *http.Request) {
		checkCodexIdentity(t, r)
		if r.Header.Get("ChatGPT-Account-Id") != "workspace" || r.Header.Get("Authorization") != "Bearer access" {
			t.Error("wrong Codex authorization")
		}
		if r.URL.Path == "/codex/responses/compact" {
			if r.Method != "POST" || r.Header.Get("Content-Encoding") != "" {
				t.Error("unexpected compact transport")
			}
			_, _ = io.WriteString(w, `{"object":"response.compaction","output":[{"type":"compaction","encrypted_content":"opaque"}]}`)
			return
		}
		if r.URL.Path != "/codex/responses" {
			t.Errorf("path %q", r.URL.Path)
		}
		if r.Method == "GET" {
			sockets.Add(1)
			w.WriteHeader(http.StatusUpgradeRequired)
			return
		}
		posts.Add(1)
		if r.Header.Get("OpenAI-Beta") != "responses=experimental" || r.Header.Get("Content-Encoding") != "zstd" || r.Header.Get("Accept") != "text/event-stream" {
			t.Error("unexpected SSE headers")
		}
		reader, err := zstd.NewReader(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		defer reader.Close()
		var body struct {
			Stream, Store bool
			Model         string
			Input         []json.RawMessage
			Include       []string
		}
		if json.NewDecoder(reader).Decode(&body) != nil || body.Model != "gpt-5.4" || len(body.Input) == 0 || !body.Stream || body.Store || len(body.Include) == 0 || body.Include[len(body.Include)-1] != "reasoning.encrypted_content" {
			t.Errorf("bad Codex request %+v", body)
		}
		writeResponsesFixture(w, "echo")
	})
	for _, tc := range []struct{ path, input, want string }{
		{"/v1/responses", `{"model":"coding","input":"text"}`, `"model":"coding"`},
		{"/v1/responses", `{"model":"coding","input":"text","stream":true}`, "event: response.completed"},
		{"/v1/responses/compact", `{"model":"coding","input":[]}`, "opaque"},
		{"/v1/chat/completions", `{"model":"coding","messages":[{"role":"user","content":"test"}]}`, "echo"},
		{"/v1/chat/completions", `{"model":"coding","messages":[{"role":"user","content":"test"}],"stream":true}`, "[DONE]"},
	} {
		w := codexRequest(t, s, token, tc.path, tc.input)
		if w.Code != 200 || !strings.Contains(w.Body.String(), tc.want) || strings.Contains(w.Body.String(), `"model":"gpt-5.4"`) {
			t.Fatalf("%s %d %s", tc.path, w.Code, w.Body)
		}
	}
	language, err := s.AgentModel(t.Context(), "user", "coding", "")
	if err != nil {
		t.Fatal(err)
	}
	answer, err := language.Generate(t.Context(), model.Call{Prompt: []model.Message{model.NewUserMessage("hi")}})
	if err != nil || len(answer.Content) == 0 {
		t.Fatalf("Agent %v %v", answer, err)
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/api/desktop/responses", strings.NewReader(`{"model":"coding","input":"hello","stream":true}`))
	s.ServeDesktopResponses(w, req, "user")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "echo") || sockets.Load() != 6 || posts.Load() != 6 {
		t.Fatalf("desktop %d %s, WS %d, POST %d", w.Code, w.Body, sockets.Load(), posts.Load())
	}
}

func TestCodexGatewayWebSocketIncremental(t *testing.T) {
	var connections, requests atomic.Int32
	s, token := codexGateway(t, func(w http.ResponseWriter, r *http.Request) {
		checkCodexIdentity(t, r)
		if r.Method != "GET" || r.Header.Get("OpenAI-Beta") != "responses_websockets=2026-02-06" || r.Header.Get("Content-Encoding") != "" {
			t.Error("expected Codex WebSocket")
			w.WriteHeader(400)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		connections.Add(1)
		for {
			var frame struct {
				Instructions string
				Type         string
				Previous     string `json:"previous_response_id"`
				Input        []json.RawMessage
				Parallel     bool `json:"parallel_tool_calls"`
			}
			if wsjson.Read(r.Context(), conn, &frame) != nil {
				return
			}
			turn := requests.Add(1)
			if frame.Instructions != "all requests" {
				t.Errorf("turn %d: instructions %q", turn, frame.Instructions)
			}
			if frame.Type != "response.create" || len(frame.Input) != 1 || frame.Parallel || (turn == 2) != (frame.Previous == "resp_1") {
				t.Errorf("turn %d, input %q prev %q", turn, frame.Input, frame.Previous)
			}
			if turn == 2 && !bytes.Contains(frame.Input[0], []byte("function_call_output")) {
				t.Error("missing output")
			}
			if turn == 1 {
				_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_id","call_id":"call_id","name":"read","arguments":"{}"}}`))
			}
			_ = conn.Write(r.Context(), websocket.MessageText, fmt.Appendf(nil, `{"type":"response.done","response":{"id":"resp_%d","status":"completed","model":"gpt-5.4","output":[],"usage":{"total_tokens":8}}}`, turn))
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	route, err := s.cachedModel(ctx, "coding")
	if err != nil {
		t.Fatal(err)
	}
	route.AllRequestsPrompt = "all requests"
	if _, err := s.PutModel(ctx, audit.Actor{}, route); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s)
	defer server.Close()
	conn, handshake, err := websocket.Dial(ctx, server.URL+"/v1/responses", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
	if handshake != nil && handshake.Body != nil {
		handshake.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	turn := func(body string) string {
		t.Helper()
		if err := conn.Write(ctx, websocket.MessageText, []byte(body)); err != nil {
			t.Fatal(err)
		}
		for {
			var evt struct {
				Type     string
				Response struct {
					ID     string
					Output []json.RawMessage
				}
				Error struct{ Code string }
			}
			if err := wsjson.Read(ctx, conn, &evt); err != nil {
				t.Fatal(err)
			}
			if evt.Type == "error" {
				return evt.Error.Code
			}
			if evt.Type == "response.completed" {
				if evt.Response.ID == "resp_1" && len(evt.Response.Output) != 1 {
					t.Fatal("lost tool call")
				}
				return evt.Response.ID
			}
		}
	}
	warm := turn(`{"type":"response.create","model":"coding","generate":false,"input":[]}`)
	if requests.Load() != 0 || !strings.HasPrefix(warm, "resp_") {
		t.Fatalf("warmup %s %d", warm, requests.Load())
	}
	first := turn(`{"type":"response.create","model":"coding","parallel_tool_calls":false,"previous_response_id":"` + warm + `","input":"read"}`)
	if first != "resp_1" {
		t.Fatal(first)
	}
	second := turn(`{"type":"response.create","model":"coding","parallel_tool_calls":false,"previous_response_id":"resp_1","input":[{"type":"function_call_output","call_id":"call_id","output":"ok"}]}`)
	if second != "resp_2" || connections.Load() != 1 {
		t.Fatalf("second %s, connections %d", second, connections.Load())
	}
	out := codexRequest(t, s, token, "/v1/responses", `{"model":"coding","previous_response_id":"resp_1","input":"again"}`)
	if out.Code != 400 || !strings.Contains(out.Body.String(), "previous_response_not_found") {
		t.Fatal(out.Body)
	}
}

func TestCodexGatewayPreflightBeforeBilling(t *testing.T) {
	var hits atomic.Int32
	s, token := codexGateway(t, func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(400) })
	standby, err := s.PutChannel(t.Context(), audit.Actor{}, Channel{Name: "standby", Protocols: []string{"completions"}, Enabled: true, Models: []string{"standby"}, Endpoint: s.codex.endpoint})
	if err != nil {
		t.Fatal(err)
	}
	paid, err := s.PutModel(t.Context(), audit.Actor{}, Model{ID: "paid", Automatic: true, APIEnabled: true, Candidates: []Candidate{{ChannelID: "channel", Model: "gpt-5.4"}, {ChannelID: standby.ID, Model: "standby"}}, Price: &Price{Name: "paid", Input: "1", Output: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	w := codexRequest(t, s, token, "/v1/chat/completions", `{"model":"paid","messages":[{"role":"user","content":"hi"}],"n":2}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "conversion_error") || !strings.Contains(w.Body.String(), "convert n") {
		t.Fatalf("conversion %d %s", w.Code, w.Body)
	}
	entry := nextTitleRelayTestLog(t, s, 0)
	assertTitleRelayTestFailure(t, entry, 400, "conversion_error")
	after, err := s.cachedModel(t.Context(), "paid")
	if err != nil || paid.Revision != after.Revision || paid.Active != after.Active || paid.ActiveKeyID != after.ActiveKeyID || hits.Load() != 0 {
		t.Fatalf("mutated route %v, calls %d", err, hits.Load())
	}
	w = codexRequest(t, s, token, "/v1/chat/completions", `{"model":"paid","messages":[{"role":"user","content":"hi"}]}`)
	if w.Code != 402 || hits.Load() != 0 {
		t.Fatalf("billing %d %s", w.Code, w.Body)
	}
}

func TestCodexGatewayAuthRetry(t *testing.T) {
	for _, status := range []int{401, 429} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var visits, refreshes atomic.Int32
			s, token := codexGateway(t, func(w http.ResponseWriter, r *http.Request) {
				checkCodexIdentity(t, r)
				visits.Add(1)
				if r.Method != "GET" {
					t.Error("business error fell back to SSE")
				}
				if r.Header.Get("Authorization") == "Bearer access" {
					w.WriteHeader(status)
					return
				}
				if !strings.HasSuffix(r.Header.Get("Authorization"), ".new") {
					t.Error("missing refreshed token")
				}
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.CloseNow()
				if _, _, err := conn.Read(r.Context()); err != nil {
					t.Error(err)
					return
				}
				_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"response.completed","response":{"id":"resp_ok","status":"completed","output":[]}}`))
			})
			mockCodexIssuer(t, s, func(w http.ResponseWriter, r *http.Request) {
				refreshes.Add(1)
				if r.FormValue("refresh_token") != "refresh" {
					t.Error("unexpected refresh")
				}
				writeCodexToken(w, "workspace", "new")
			})
			w := codexRequest(t, s, token, "/v1/responses", `{"model":"coding","input":"hello"}`)
			if status == 401 && (w.Code != 200 || visits.Load() != 2 || refreshes.Load() != 1) || status == 429 && (w.Code != 429 || visits.Load() != 1 || refreshes.Load() != 0) {
				t.Fatalf("%d %s, requests %d refreshes %d", w.Code, w.Body, visits.Load(), refreshes.Load())
			}
		})
	}
}

func TestCodexGatewayDoesNotReplayStartedTurns(t *testing.T) {
	for _, tc := range []struct {
		name, events, want string
		stream             bool
		status             int
	}{
		{"created", `{"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}`, "upstream_error", false, 502},
		{"partial", `{"type":"response.output_text.delta","delta":"partial"}`, "upstream_error", true, 200},
		{"invalid", `{"type":"error","code":"context_length_exceeded","message":"too long"}`, "context_length_exceeded", true, 400},
		{"failed", `{"type":"response.done","response":{"status":"failed","error":{"code":"context_length_exceeded"}}}`, "context_length_exceeded", false, 400},
		{"incomplete", `{"type":"response.done","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[]}}`, "max_output_tokens", false, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			s, token := codexGateway(t, func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if r.Method != "GET" {
					w.WriteHeader(500)
					return
				}
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.CloseNow()
				if _, _, err := conn.Read(r.Context()); err != nil {
					t.Error(err)
					return
				}
				_ = conn.Write(r.Context(), websocket.MessageText, []byte(tc.events))
			})
			other, err := s.PutChannel(t.Context(), audit.Actor{}, Channel{Name: "fallback", Protocols: []string{"responses"}, Enabled: true, Models: []string{"other"}, Endpoint: s.codex.endpoint})
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.PutModel(t.Context(), audit.Actor{}, Model{ID: "automatic", Automatic: true, APIEnabled: true, Candidates: []Candidate{{ChannelID: "channel", Model: "gpt-5.4"}, {ChannelID: other.ID, Model: "other"}}})
			if err != nil {
				t.Fatal(err)
			}
			w := codexRequest(t, s, token, "/v1/responses", fmt.Sprintf(`{"model":"automatic","input":"test","stream":%t}`, tc.stream))
			if hits.Load() != 1 || w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
				t.Fatalf("hits %d, %d %s", hits.Load(), w.Code, w.Body)
			}
		})
	}
}

type cancelOnWrite struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w cancelOnWrite) Write(b []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(b)
	w.cancel()
	return n, err
}

func TestStreamDeliveryDeterminesSettlement(t *testing.T) {
	for _, terminal := range []bool{true, false} {
		t.Run(fmt.Sprint(terminal), func(t *testing.T) {
			service, _ := newTitleRelayTest(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if !terminal {
					_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n")
					return
				}
				const message = "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[],\"usage\":{\"total_tokens\":%d}}}\n\n"
				_, _ = fmt.Fprintf(w, message+message, 7, 91)
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			w := cancelOnWrite{httptest.NewRecorder(), cancel}
			enc, _ := zstd.NewWriter(nil)
			defer enc.Close()
			body := enc.EncodeAll([]byte(`{"model":"fixture","input":"test","stream":true}`), nil)
			req := httptest.NewRequestWithContext(ctx, "POST", "/v1/responses", bytes.NewReader(body))
			req.Header.Set("Content-Encoding", "zstd")
			service.execute(w, req, "fixture", true, nil)
			entry := nextTitleRelayTestLog(t, service, 0)
			if terminal && (entry.State != "succeeded" || !bytes.Contains(entry.Usage, []byte(`"total_tokens":7`)) || strings.Contains(w.Body.String(), "91")) ||
				!terminal && entry.State != "canceled" {
				t.Fatalf("state %s usage %s body %s", entry.State, entry.Usage, w.Body)
			}
		})
	}
}
