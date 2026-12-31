package coding

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"sync/atomic"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/core/prompt"
)

func TestDeepSeekResponsesToolContinuationRetry(t *testing.T) {
	const missing = "The `reasoning_text` in the thinking mode must be passed back to the API."
	for _, tc := range []struct {
		name, model, code, message string
		limit, retries             int
	}{
		{"direct", "deepseek-flash", "invalid_request_error", missing, 3, 1},
		{"relay alias", "alias", "missing_reasoning", "Missing reasoning", 3, 1},
		{"disabled", "deepseek-flash", "invalid_request_error", missing, 0, 0},
		{"bad request", "deepseek-flash", "invalid_request_error", "Invalid tool arguments", 3, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			content := []any{map[string]any{"type": "reasoning_text", "text": " Check the result.\n"}}
			c, _ := remoteProtocolFixture(t, "responses", &tc.limit, func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Model string
					Input []map[string]any
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					return
				}
				if request.Model != tc.model {
					t.Errorf("wire model = %q", request.Model)
				}
				step := requests.Add(1)
				if step == 1 {
					w.Header().Set("Content-Type", "text/event-stream")
					summary := []any{map[string]any{"type": "summary_text", "text": "Preview"}}
					output := []any{
						map[string]any{"type": "reasoning", "id": "rs", "encrypted_content": "opaque", "summary": summary, "content": content},
						map[string]any{"type": "function_call", "call_id": "call", "name": "codemode", "arguments": jsonText(map[string]string{"code": "return 'recorded'"})},
					}
					responseEvent(w, "response.completed", map[string]any{"response": map[string]any{"status": "completed", "output": output}})
					return
				}
				if n := len(request.Input); n < 3 {
					t.Errorf("incomplete tool continuation: %d items", n)
				} else {
					reason, call, result := request.Input[n-3], request.Input[n-2], request.Input[n-1]
					var want any = content
					if tc.model == "alias" && step == 2 {
						want = nil
					}
					if reason["type"] != "reasoning" || reason["id"] != "rs" || reason["encrypted_content"] != "opaque" || !reflect.DeepEqual(reason["content"], want) {
						t.Errorf("attempt %d replayed reasoning %+v", step, reason)
					}
					if call["type"] != "function_call" || call["call_id"] != "call" || result["type"] != "function_call_output" || result["call_id"] != "call" || result["output"] != "recorded" {
						t.Errorf("attempt %d replayed call %+v and result %+v", step, call, result)
					}
				}
				if step == 2 {
					w.Header().Set("Retry-After-Ms", "7")
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprintf(w, `{"error":{"type":"invalid_request_error","code":%q,"message":%q}}`, tc.code, tc.message)
					return
				}
				sendResponseTextSSE(w, "Done", true)
			})
			c.Host.Models = nil
			c.Host.Config.Models["fixture"] = setting.Model{ID: tc.model}
			if err := c.ChangeModel(t.Context(), "fixture", "low"); err != nil {
				t.Fatal(err)
			}
			run, err := c.Start(t.Context(), prompt.Execute, "Check the result.")
			if err != nil {
				t.Fatal(err)
			}
			result, err := run.Wait(t.Context())
			if (err != nil) != (tc.retries == 0) {
				t.Fatalf("unexpected error for %d retries: %v", tc.retries, err)
			}
			if err == nil && result.Response.Content.Text() != "Done" {
				t.Fatalf("unexpected final reply %q", result.Response.Content.Text())
			}
			state, err := c.Store.Load(t.Context(), c.Session.ID())
			if err != nil {
				t.Fatal(err)
			}
			calls, retries := 0, 0
			for _, event := range state.Events {
				switch event.Kind {
				case "tool.call":
					calls++
				case "model.retry":
					retries++
					var retry session.RetryStatus
					if json.Unmarshal(event.Data, &retry) != nil || retry.Attempt != 1 || retry.Limit != tc.limit || retry.DelayMS != 7 {
						t.Errorf("unexpected retry %s", event.Data)
					}
				}
			}
			if int(requests.Load()) != 2+tc.retries || calls != 1 || retries != tc.retries {
				t.Fatalf("requests=%d tool calls=%d retries=%d", requests.Load(), calls, retries)
			}
		})
	}
}
