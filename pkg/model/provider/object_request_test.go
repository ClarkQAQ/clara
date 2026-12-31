package provider

import (
	"context"
	"testing"

	"clara/pkg/model"
)

func TestObjectRequestAndRepair(t *testing.T) {
	for _, api := range []API{APIChatCompletions, APIResponses} {
		t.Run(string(api), func(t *testing.T) {
			server := newMockServer()
			defer server.close()
			const raw = `{"answer":`
			server.prepareJSONResponse(map[string]any{"content": raw})
			if api == APIResponses {
				server.response = map[string]any{
					"id": "resp_123", "status": "completed",
					"output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": raw}}}},
					"usage":  map[string]any{"input_tokens": 4, "output_tokens": 30, "total_tokens": 34},
				}
			}
			client, err := New(WithAPI(api), WithBaseURL(server.server.URL))
			if err != nil {
				t.Fatal(err)
			}
			lm, err := client.LanguageModel(t.Context(), "test-model")
			if err != nil {
				t.Fatal(err)
			}
			repairs := 0
			resp, err := lm.GenerateObject(t.Context(), model.ObjectCall{
				Prompt: testPrompt, UserAgent: "clara-test", Headers: map[string]string{"X-Request": "custom"},
				Schema: model.Schema{Type: "object", Required: []string{"answer"}, Properties: map[string]*model.Schema{"answer": {Type: "string"}}},
				RepairText: func(_ context.Context, text string, cause error) (string, error) {
					if text != raw || cause == nil {
						t.Fatalf("repair input %q, %v", text, cause)
					}
					repairs++
					return `{"answer":"ok"}`, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if repairs != 1 || resp.RawText != raw || resp.Usage.TotalTokens != 34 || len(server.calls) != 1 {
				t.Fatalf("repairs %d, response %+v, calls %d", repairs, resp, len(server.calls))
			}
			request := server.calls[0]
			if request.headers["User-Agent"] != "clara-test" || request.headers["X-Request"] != "custom" {
				t.Fatalf("call headers: %v", request.headers)
			}
			var format map[string]any
			if api == APIResponses {
				format = request.body["text"].(map[string]any)["format"].(map[string]any)
			} else {
				format = request.body["response_format"].(map[string]any)["json_schema"].(map[string]any)
			}
			if format["name"] != "response" || format["schema"].(map[string]any)["additionalProperties"] != false {
				t.Fatalf("unexpected structured format: %v", format)
			}
		})
	}
}
