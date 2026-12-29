package relay_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clara/pkg/model/relay"
	"github.com/stretchr/testify/require"
)

const replayReasoning = `{"type":"reasoning","id":"rs","status":"completed","summary":[],"encrypted_content":"opaque","content":[{"type":"reasoning_text","text":"  分析\n"},{"type":"reasoning_text","text":"next "}]}`

func TestResponsesReasoningToChat(t *testing.T) {
	var request struct{ Messages []json.RawMessage }
	handler := protocolHandler(t, relay.ProtocolCompletions, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"choices":[{"index":0,"delta":{"reasoning_content":"thought","content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	})
	body := `{"model":"coding","input":[
		{"role":"user","content":"question"},` + replayReasoning + `,
		{"role":"assistant","content":"checking"},
		{"type":"function_call","call_id":"a","name":"clock","arguments":"{}"},
		{"type":"custom_tool_call","call_id":"b","name":"codemode","input":"text(1)"},
		{"type":"function_call_output","call_id":"a","output":"now"},
		{"type":"custom_tool_call_output","call_id":"b","output":"1"},
		{"type":"reasoning","content":[{"type":"reasoning_text","text":"second"}]},
		{"type":"function_call","call_id":"c","name":"clock","arguments":"{}"},
		{"type":"function_call_output","call_id":"c","output":"later"}
	]}`
	result := protocolRequest(t, handler, "/v1/responses", body)
	require.Equal(t, 200, result.Code, result.Body.String())
	require.Len(t, request.Messages, 6)
	require.JSONEq(t, `{"role":"assistant","reasoning_content":"  分析\nnext ","content":"checking","tool_calls":[
		{"type":"function","id":"a","function":{"name":"clock","arguments":"{}"}},
		{"type":"function","id":"b","function":{"name":"codemode","arguments":"{\"code\":\"text(1)\"}"}}
	]}`, string(request.Messages[1]))
	require.JSONEq(t, `{"role":"assistant","reasoning_content":"second","tool_calls":[{"type":"function","id":"c","function":{"name":"clock","arguments":"{}"}}]}`, string(request.Messages[4]))
	require.Contains(t, result.Body.String(), `"type":"reasoning_text"`)
}

func TestRejectLossyReasoningConversion(t *testing.T) {
	for _, item := range []string{
		`{"type":"reasoning","id":"rs","encrypted_content":"opaque","summary":[]}`,
		`{"type":"reasoning","summary":[{"type":"summary_text","text":"summary"}]}`,
		`{"type":"reasoning","content":[{"type":"summary_text","text":"summary"}]}`,
		`{"type":"reasoning","content":[{"type":"reasoning_text","text":""}]}`,
		`{"type":"reasoning","content":[{"type":"reasoning_text","text":null}]}`,
		`{"type":"reasoning","content":[{"type":"reasoning_text","text":"raw","extension":true}]}`,
	} {
		body := []byte(`{"model":"coding","input":[` + item + `]}`)
		require.ErrorContains(t, relay.ValidateConversion("/v1/responses", body, relay.ProtocolCompletions), "input[0].content")
		require.NoError(t, relay.ValidateConversion("/v1/responses", body, relay.ProtocolResponses))
	}
}

func TestReasoningToResponses(t *testing.T) {
	const chat = `{"model":"coding","messages":[
		{"role":"assistant","content":"checking","reasoning_content":"  分析\nnext ","tool_calls":[{"type":"function","id":"a","function":{"name":"clock","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"a","content":"now"}
	]}`
	const codeMode = `{"model":"coding","tools":[{"type":"custom","name":"codemode"}],"input":[` + replayReasoning + `,
		{"type":"custom_tool_call","name":"codemode","call_id":"a","input":"text(1)"},
		{"type":"custom_tool_call_output","call_id":"a","output":"1"}
	]}`
	for _, tc := range []struct {
		model, path, body, reasoning string
		index                        int
	}{
		{"deepseek-flash", "/v1/chat/completions", chat, `{"type":"reasoning","summary":[],"content":[{"type":"reasoning_text","text":"  分析\nnext "}]}`, 0},
		{"gpt-5", "/v1/chat/completions", chat, `{"type":"reasoning","summary":[{"type":"summary_text","text":"  分析\nnext "}]}`, 1},
		{"deepseek-flash", "/v1/responses", codeMode, replayReasoning, 0},
	} {
		t.Run(tc.model+tc.path, func(t *testing.T) {
			var request struct{ Input []json.RawMessage }
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: "+`{"type":"response.completed","response":{"status":"completed","output":[`+replayReasoning+`,{"type":"message","content":[{"type":"output_text","text":"ok"}]}]}}`+"\n\n")
			}))
			defer server.Close()
			result := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, tc.path, strings.NewReader(tc.body))
			relay.Converter{}.ServeHTTP(result, req, "coding", relay.Upstream{BaseURL: server.URL, Model: tc.model, Protocol: relay.ProtocolResponses})
			require.Equal(t, 200, result.Code, result.Body.String())
			require.GreaterOrEqual(t, len(request.Input), 3)
			require.JSONEq(t, tc.reasoning, string(request.Input[tc.index]))
			require.Contains(t, string(request.Input[len(request.Input)-2]), `"type":"function_call"`)
			if tc.path == "/v1/responses" {
				require.Contains(t, result.Body.String(), `"type":"reasoning_text"`)
			} else {
				require.Contains(t, result.Body.String(), `"reasoning_content":"  分析\nnext "`)
			}
		})
	}
}

func TestDeepSeekStreamSeparatesSummaryFromReasoning(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []string{
			`{"type":"response.reasoning_summary_text.delta","item_id":"rs","delta":"preview"}`,
			`{"type":"response.reasoning_text.delta","item_id":"rs","delta":"raw"}`,
			`{"type":"response.completed","response":{"status":"completed","output":[{"type":"reasoning","id":"rs","summary":[{"type":"summary_text","text":"preview"}],"content":[{"type":"reasoning_text","text":"raw"}]},{"type":"function_call","name":"codemode","call_id":"a","arguments":"{\"code\":\"text(1)\"}"}]}}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}))
	defer server.Close()
	for _, tc := range []struct{ path, body, want string }{
		{"/v1/chat/completions", `{"model":"coding","messages":[],"stream":true}`, `"reasoning_content":"raw"`},
		{"/v1/responses", `{"model":"coding","input":[],"tools":[{"type":"custom","name":"codemode"}],"stream":true}`, `"type":"reasoning_text"`},
	} {
		result := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, tc.path, strings.NewReader(tc.body))
		relay.Converter{}.ServeHTTP(result, req, "coding", relay.Upstream{BaseURL: server.URL, Model: "deepseek-flash", Protocol: relay.ProtocolResponses})
		body := result.Body.String()
		require.Contains(t, body, tc.want)
		require.NotContains(t, body, "preview")
		require.NotContains(t, body, "response.failed")
	}
}
