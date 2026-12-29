package relay_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"clara/pkg/model/relay"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

func protocolHandler(t *testing.T, protocol relay.Protocol, serve http.HandlerFunc) http.Handler {
	t.Helper()
	server := httptest.NewServer(serve)
	t.Cleanup(server.Close)
	handler, err := relay.New(relay.Config{Upstreams: map[string]relay.Upstream{"coding": {Protocol: protocol, BaseURL: server.URL + "/v1", Model: "real"}}})
	require.NoError(t, err)
	return handler
}

func protocolRequest(t *testing.T, h http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body)))
	return w
}

func TestValidateConversionBeforeCallingUpstream(t *testing.T) {
	var calls atomic.Int32
	for _, tc := range []struct {
		path, body, field string
		target            relay.Protocol
	}{
		{"/v1/chat/completions", `{"model":"coding","messages":[],"n":2,"stream":true}`, "n", relay.ProtocolResponses},
		{"/v1/chat/completions", `{"model":"coding","messages":[{"role":"user","content":[{"type":"input_audio"}]}]}`, "messages[0].content[0].type", relay.ProtocolResponses},
		{"/v1/responses", `{"model":"coding","input":"q","reasoning":{"summary":"auto"}}`, "reasoning.summary", relay.ProtocolCompletions},
		{"/v1/responses", `{"model":"coding","input":"q","tools":[{"type":"web_search"}]}`, "tools[0].type", relay.ProtocolCompletions},
		{"/v1/responses", `{"model":"coding","input":[{"type":"compaction","encrypted_content":"opaque"}]}`, "input[0].type", relay.ProtocolCompletions},
		{"/v1/responses", `{"model":"coding","input":"q","metadata":{"n":"1"},"extension":false}`, "extension", relay.ProtocolCompletions},
		{"/v1/responses/compact", `{"model":"coding","input":[]}`, "responses/compact", relay.ProtocolCompletions},
	} {
		t.Run(tc.field, func(t *testing.T) {
			require.ErrorContains(t, relay.ValidateConversion(tc.path, []byte(tc.body), tc.target), tc.field)
			native := relay.ProtocolResponses
			if tc.target == native {
				native = relay.ProtocolCompletions
			}
			require.NoError(t, relay.ValidateConversion(tc.path, []byte(tc.body), native))
			h := protocolHandler(t, tc.target, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
			w := protocolRequest(t, h, tc.path, tc.body)
			require.Equal(t, http.StatusBadRequest, w.Code)
			require.Contains(t, w.Body.String(), "conversion_error")
			require.Contains(t, w.Body.String(), tc.field)
		})
	}
	require.Zero(t, calls.Load())
}

func TestConversionKeepsDeveloperSchemaAndExplicitValues(t *testing.T) {
	var request map[string]json.RawMessage
	h := protocolHandler(t, relay.ProtocolResponses, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"type":"response.done","response":{"status":"completed","model":"real","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}]}}`+"\n\n")
	})
	w := protocolRequest(t, h, "/v1/chat/completions", `{"model":"coding","messages":[{"role":"developer","content":[{"type":"text","text":"one"},{"type":"text","text":"two"}]},{"role":"assistant","content":"hello","tool_calls":[{"type":"function","id":"c","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c","content":"done"}],"tools":[{"type":"function","function":{"name":"f","strict":false}}],"response_format":{"type":"json_schema","json_schema":{"name":"answer","strict":false,"schema":{"type":"object"}}},"parallel_tool_calls":false,"temperature":0,"store":false}`)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"model":"coding"`)
	require.JSONEq(t, `{"format":{"type":"json_schema","name":"answer","strict":false,"schema":{"type":"object"}}}`, string(request["text"]))
	require.Contains(t, string(request["tools"]), `"strict":false`)
	require.Equal(t, "false", string(request["store"]))
	require.Equal(t, "false", string(request["parallel_tool_calls"]))
	require.Equal(t, "0", string(request["temperature"]))
	var items []map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(request["input"], &items))
	require.Len(t, items, 4)
	require.Equal(t, `"developer"`, string(items[0]["role"]))
	require.JSONEq(t, `[{"type":"input_text","text":"one"},{"type":"input_text","text":"two"}]`, string(items[0]["content"]))
	require.Equal(t, `"message"`, string(items[1]["type"]))
	require.Equal(t, `"c"`, string(items[2]["call_id"]))
	require.Equal(t, `"c"`, string(items[3]["call_id"]))
}

func TestNativeCompactNoFallback(t *testing.T) {
	var calls atomic.Int32
	const output = `{"id":"compact","object":"response.compaction","output":[{"type":"compaction","encrypted_content":"opaque","extra":0}]}`
	h := protocolHandler(t, relay.ProtocolResponses, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses/compact" {
			t.Errorf("unexpected inference %s", r.URL.Path)
		}
		if calls.Add(1) == 1 {
			http.Error(w, "unsupported", 404)
			return
		}
		io.WriteString(w, output)
	})
	for _, status := range []int{400, 200} {
		w := protocolRequest(t, h, "/v1/responses/compact", `{"model":"coding","input":[]}`)
		require.Equal(t, status, w.Code)
		if status == 200 {
			require.JSONEq(t, output, w.Body.String())
		}
	}
	require.Equal(t, int32(2), calls.Load())
}

func TestNativeChatChoicesAndUsage(t *testing.T) {
	h := protocolHandler(t, relay.ProtocolCompletions, func(w http.ResponseWriter, r *http.Request) {
		var data map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil || string(data["extension"]) != "false" || string(data["model"]) != `"real"` {
			t.Errorf("request: %s, %v", data, err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"model":"real","choices":[{"index":1,"delta":{"content":"b"},"finish_reason":"stop"},{"index":0,"delta":{"content":"a"},"finish_reason":"stop"}]}

data: {"model":"real","choices":[],"usage":{"total_tokens":5}}

data: [DONE]

`)
	})
	for _, usage := range []bool{true, false} {
		w := protocolRequest(t, h, "/v1/chat/completions", fmt.Sprintf(`{"model":"coding","messages":[],"extension":false,"n":2,"stream":true,"stream_options":{"include_usage":%t}}`, usage))
		require.Contains(t, w.Body.String(), `"model":"coding"`)
		require.Contains(t, w.Body.String(), `"index":1`)
		require.Contains(t, w.Body.String(), "[DONE]")
		require.Equal(t, usage, strings.Contains(w.Body.String(), `"usage"`))
	}
}

func TestResponsesAggregation(t *testing.T) {
	const message = `{"type":"response.output_item.done","output_index":1,"item":{"type":"message","phase":"final_answer","id":"m"}}`
	const reasoning = `{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"r","encrypted_content":"opaque"}}`
	const completed = `{"type":"response.done","response":{"status":"completed","output":[{"type":"reasoning","id":"r","summary":[]}]}}`
	aggregate := func(events ...string) ([]byte, error) {
		return relay.AggregateResponses(strings.NewReader("data: " + strings.Join(events, "\n\ndata: ") + "\n\n"))
	}
	raw, err := aggregate(message, reasoning, completed)
	require.NoError(t, err)
	require.JSONEq(t, `{"status":"completed","output":[{"type":"reasoning","id":"r","summary":[],"encrypted_content":"opaque"},{"type":"message","phase":"final_answer","id":"m"}]}`, string(raw))
	for _, events := range [][]string{
		{"[DONE]"}, {reasoning}, {"{"}, {reasoning, reasoning, completed},
		{strings.Replace(message, `"output_index":1`, `"output_index":2`, 1), completed},
		{`{"type":"response.completed","response":{"status":"in_progress"}}`},
		{`{"type":"response.failed","response":{"error":{"message":"failed"}}}`},
		{`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","name":"f","call_id":"c"}}`, `{"type":"response.completed","response":{"output":[]}}`},
	} {
		_, err := aggregate(events...)
		require.Error(t, err, events)
	}
}

func TestWebSocketPrewarmAndContinuationReset(t *testing.T) {
	var calls atomic.Int32
	h := protocolHandler(t, relay.ProtocolResponses, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input    []json.RawMessage
			Previous string `json:"previous_response_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Previous != "" {
			t.Errorf("request %+v %v", req, err)
		}
		if calls.Add(1) == 1 {
			if len(req.Input) != 2 {
				t.Errorf("expected initial input and follow-up once: %s", req.Input)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: "+`{"type":"response.completed","response":{"id":"r1","status":"completed","output":[{"type":"function_call","call_id":"c","name":"f","arguments":"{}"}]}}`+"\n\n")
			return
		}
		if len(req.Input) != 4 {
			t.Errorf("expected prior history and one result: %s", req.Input)
		}
		http.Error(w, "failed", 500)
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	dial := func() *websocket.Conn {
		conn, _, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/responses", nil) //nolint:bodyclose // The WebSocket owns the response.
		require.NoError(t, err)
		t.Cleanup(func() { conn.CloseNow() })
		return conn
	}
	read := func(conn *websocket.Conn) map[string]any {
		var frame map[string]any
		require.NoError(t, wsjson.Read(t.Context(), conn, &frame))
		return frame
	}
	conn := dial()
	require.NoError(t, wsjson.Write(t.Context(), conn, map[string]any{"type": "response.create", "model": "coding", "store": false, "generate": false, "input": "one"}))
	require.Equal(t, "response.created", read(conn)["type"])
	warm := read(conn)["response"].(map[string]any)
	require.Zero(t, calls.Load())
	require.NoError(t, wsjson.Write(t.Context(), conn, map[string]any{"type": "response.create", "model": "coding", "store": false, "input": "two", "previous_response_id": warm["id"]}))
	require.Equal(t, "response.completed", read(conn)["type"])
	follow := map[string]any{"type": "response.create", "model": "coding", "store": false, "previous_response_id": "r1", "input": []any{map[string]string{"type": "function_call_output", "call_id": "c", "output": "value"}}}
	for _, attempt := range []struct {
		conn   *websocket.Conn
		status float64
	}{{dial(), 400}, {conn, 500}, {conn, 400}} {
		require.NoError(t, wsjson.Write(t.Context(), attempt.conn, follow))
		frame := read(attempt.conn)
		require.Equal(t, attempt.status, frame["status"])
		if attempt.status == 400 {
			require.Equal(t, "previous_response_not_found", frame["error"].(map[string]any)["code"])
		}
	}
	require.Equal(t, int32(2), calls.Load())
}

func TestWebSocketDisconnectCancelsUpstream(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	h := protocolHandler(t, relay.ProtocolResponses, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
		close(stopped)
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	conn, _, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/responses", nil) //nolint:bodyclose // The WebSocket owns the response.
	require.NoError(t, err)
	defer conn.CloseNow()
	require.NoError(t, wsjson.Write(t.Context(), conn, map[string]any{"type": "response.create", "model": "coding", "input": "waiting"}))
	<-started
	require.NoError(t, conn.CloseNow())
	<-stopped
}

func TestCompressedRequestPreservesNativeOptions(t *testing.T) {
	h := protocolHandler(t, relay.ProtocolResponses, func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil || r.Header.Get("Content-Encoding") != "" || !bytes.Contains(raw, []byte(`"parallel_tool_calls":false`)) {
			t.Errorf("decoded request %s: %v", raw, err)
		}
		_, _ = io.WriteString(w, `{"id":"resp","model":"real","status":"completed","output":[]}`)
	})
	enc, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	defer enc.Close()
	raw := enc.EncodeAll([]byte(`{"model":"coding","input":"hello","parallel_tool_calls":false}`), nil)
	for _, body := range [][]byte{raw, raw[:len(raw)/2]} {
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", bytes.NewReader(body))
		req.Header.Set("Content-Encoding", "zstd")
		h.ServeHTTP(w, req)
		if len(body) == len(raw) {
			require.Equal(t, 200, w.Code)
			require.Contains(t, w.Body.String(), `"model":"coding"`)
		} else {
			require.Equal(t, 400, w.Code)
		}
	}
}

func TestConvertedContextRejection(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target relay.Protocol
		status int
		data   string
	}{
		{"chat_http", relay.ProtocolCompletions, 400, `{"error":{"code":"context_length_exceeded","message":"rejected"}}`},
		{"chat_sse", relay.ProtocolCompletions, 200, `{"error":{"code":"context_length_exceeded","message":"rejected"}}`},
		{"chat_finish", relay.ProtocolCompletions, 200, `{"choices":[{"index":0,"finish_reason":"model_context_window_exceeded"}]}`},
		{"responses_http", relay.ProtocolResponses, 413, ""},
		{"responses_sse", relay.ProtocolResponses, 200, `{"type":"error","code":"context_length_exceeded","message":"rejected"}`},
		{"responses_failed", relay.ProtocolResponses, 200, `{"type":"response.failed","response":{"status":"failed","error":{"code":"context_length_exceeded","message":"rejected"}}}`},
		{"responses_incomplete", relay.ProtocolResponses, 200, `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"model_context_window_exceeded"}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := protocolHandler(t, tc.target, func(w http.ResponseWriter, _ *http.Request) {
				if tc.status != 200 {
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.data)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprintf(w, "data: %s\n\n", tc.data)
			})
			path, body := "/v1/responses", `{"model":"coding","input":"q"}`
			if tc.target == relay.ProtocolResponses {
				path, body = "/v1/chat/completions", `{"model":"coding","messages":[{"role":"user","content":"q"}]}`
			}
			result := protocolRequest(t, handler, path, body)
			require.Equal(t, http.StatusBadGateway, result.Code, result.Body.String())
			require.Contains(t, result.Body.String(), "context_length_exceeded")
		})
	}
}
