package provider

import (
	"encoding/json"
	"testing"

	"clara/pkg/model"
)

func TestSuggestionRefusalKeepsUsage(t *testing.T) {
	for _, tc := range []struct {
		api   API
		reply string
	}{
		{APIChatCompletions, `{
			"choices":[{"finish_reason":"stop","message":{"role":"assistant","refusal":"Declined"}}],
			"usage":{"prompt_tokens":20,"completion_tokens":2,"total_tokens":22,"prompt_tokens_details":{"cached_tokens":15}}
		}`},
		{APIResponses, `{
			"status":"completed","output":[{"type":"message","role":"assistant","content":[
				{"type":"refusal","refusal":"Declined"},{"type":"output_text","text":"Extra text"}
			]}],
			"usage":{"input_tokens":20,"output_tokens":2,"total_tokens":22,"input_tokens_details":{"cached_tokens":15}}
		}`},
	} {
		t.Run(string(tc.api), func(t *testing.T) {
			server := newMockServer()
			defer server.close()
			if err := json.Unmarshal([]byte(tc.reply), &server.response); err != nil {
				t.Fatal(err)
			}
			client, err := New(WithAPI(tc.api), WithBaseURL(server.server.URL))
			if err != nil {
				t.Fatal(err)
			}
			language, err := client.LanguageModel(t.Context(), "gpt-4.1")
			if err != nil {
				t.Fatal(err)
			}
			call := model.Call{Prompt: testPrompt}
			want := model.Usage{InputTokens: 5, OutputTokens: 2, TotalTokens: 22, CacheReadTokens: 15, CacheReadReported: true}
			for _, predict := range []bool{false, true} {
				ctx := model.WithSuggestionRequest(t.Context(), &model.SuggestionRequest{Predict: predict})
				response, err := language.Generate(ctx, call)
				if err != nil || response == nil || response.Usage != want {
					t.Fatalf("predict=%t response=%+v err=%v", predict, response, err)
				}
				if predict {
					if len(response.Content) != 0 || response.FinishReason != model.FinishReasonContentFilter {
						t.Fatalf("refusal surfaced as suggestion: %+v", response)
					}
				} else if response.Content.Text() != "Declined" || response.FinishReason != model.FinishReasonStop {
					t.Fatalf("foreground refusal changed: %+v", response)
				}
			}
		})
	}
}
