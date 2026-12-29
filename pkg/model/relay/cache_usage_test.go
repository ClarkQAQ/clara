package relay_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"clara/pkg/model/relay"
)

func TestConversionPreservesReportedCacheUsage(t *testing.T) {
	for _, tc := range []struct{ name, details, want string }{
		{"missing", `{}`, ""},
		{"null", `{"cached_tokens":null}`, ""},
		{"miss", `{"cached_tokens":0}`, "0"},
		{"hit", `{"cached_tokens":11}`, "11"},
	} {
		for _, target := range []relay.Protocol{relay.ProtocolCompletions, relay.ProtocolResponses} {
			t.Run(string(target)+"/"+tc.name, func(t *testing.T) {
				path, body, details := "/v1/responses", `{"model":"coding","input":"task"}`, "input_tokens_details"
				if target == relay.ProtocolResponses {
					path, body, details = "/v1/chat/completions", `{"model":"coding","messages":[{"role":"user","content":"task"}]}`, "prompt_tokens_details"
				}
				h := protocolHandler(t, target, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					if target == relay.ProtocolCompletions {
						fmt.Fprintf(w, `data: {"id":"c","model":"real","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":21,"completion_tokens":2,"total_tokens":23,"prompt_tokens_details":%s}}`+"\n\ndata: [DONE]\n\n", tc.details)
					} else {
						fmt.Fprintf(w, `data: {"type":"response.done","response":{"id":"r","status":"completed","model":"real","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":21,"output_tokens":2,"total_tokens":23,"input_tokens_details":%s}}}`+"\n\n", tc.details)
					}
				})
				w := protocolRequest(t, h, path, body)
				var result struct{ Usage map[string]json.RawMessage }
				var count map[string]json.RawMessage
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || string(result.Usage["total_tokens"]) != "23" ||
					json.Unmarshal(result.Usage[details], &count) != nil || string(count["cached_tokens"]) != tc.want {
					t.Fatalf("unexpected usage: %d %s", w.Code, w.Body)
				}
			})
		}
	}
}
