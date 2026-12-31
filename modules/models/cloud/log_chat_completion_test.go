package relay

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"clara/internal/selected/observability/cloud"
)

func observeChatLogChunks(t *testing.T, completion *chatLogCompletion, chunks ...string) {
	t.Helper()
	for _, chunk := range chunks {
		var frame map[string]json.RawMessage
		if err := json.Unmarshal([]byte(chunk), &frame); err != nil {
			t.Fatal(err)
		}
		completion.observe(frame)
	}
}

func TestChatLogCompletionAggregatesIndexedDeltas(t *testing.T) {
	completion := newChatLogCompletion(2048)
	observeChatLogChunks(t, completion,
		`{"object":"chat.completion.chunk","id":"chat-1","model":"alias","created":1,"service_tier":"default","system_fingerprint":"fp","choices":[{"index":2,"delta":{"role":"assistant","content":null,"reasoning_content":"step "}},{"index":0,"delta":{"role":"assistant","content":"hel","audio":{"id":"audio-1","data":"YWJj","transcript":"hell"}},"logprobs":null}],"usage":null}`,
		`{"id":"chat-1","choices":[{"index":2,"delta":{"reasoning_content":"one","tool_calls":[{"index":1,"id":"custom","type":"custom","custom":{"name":"edit","input":"pa"}},{"index":0,"id":"lookup","type":"function","function":{"name":"look","arguments":"{\"x\":"}}]}},{"index":0,"delta":{"content":"lo","refusal":"n","audio":{"data":"ZA==","transcript":"o","expires_at":2}},"logprobs":{"content":[{"token":"hello","logprob":-1}],"refusal":null}}]}`,
		`{"choices":[{"index":2,"delta":{"tool_calls":[{"index":0,"function":{"name":"up","arguments":"1}"}},{"index":1,"custom":{"input":"tch"}}]},"finish_reason":"tool_calls"},{"index":0,"delta":{"refusal":"o","function_call":{"name":"legacy","arguments":"["}},"logprobs":{"content":[{"token":"!","logprob":-2}],"refusal":[{"token":"no","logprob":-3}]}}]}`,
		`{"choices":[{"index":0,"delta":{"function_call":{"arguments":"]"}},"finish_reason":"stop"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":4,"total_tokens":14}}`,
	)
	body := completion.body()
	if body.State != requestlog.StateSaved || body.Format != requestlog.JSONFormat {
		t.Fatalf("body: %+v", body)
	}
	want := `{
		"object":"chat.completion","id":"chat-1","model":"alias","created":1,"service_tier":"default","system_fingerprint":"fp",
		"choices":[
			{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"hello","refusal":"no","function_call":{"name":"legacy","arguments":"[]"},"audio":{"id":"audio-1","data":"YWJjZA==","transcript":"hello","expires_at":2}},"logprobs":{"content":[{"token":"hello","logprob":-1},{"token":"!","logprob":-2}],"refusal":[{"token":"no","logprob":-3}]}},
			{"index":2,"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"reasoning_content":"step one","tool_calls":[{"id":"lookup","type":"function","function":{"name":"lookup","arguments":"{\"x\":1}"}},{"id":"custom","type":"custom","custom":{"name":"edit","input":"patch"}}]}}
		],"usage":{"prompt_tokens":10,"completion_tokens":4,"total_tokens":14}
	}`
	var gotJSON, wantJSON any
	if err := json.Unmarshal(body.Data, &gotJSON); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &wantJSON); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotJSON, wantJSON) {
		t.Fatalf("body JSON: %s\nwant: %s", body.Data, want)
	}
}

func TestChatLogCompletionLimitsTheFinalJSON(t *testing.T) {
	const chunk = `{"object":"chat.completion.chunk","id":"chat-1","model":"alias","choices":[{"index":0,"delta":{"content":"<"},"finish_reason":null}]}`
	const finish = `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`
	chunks := make([]string, 60)
	for i := range chunks {
		chunks[i] = chunk
	}
	chunks = append(chunks, finish)
	complete := func(limit int) *chatLogCompletion {
		completion := newChatLogCompletion(limit)
		observeChatLogChunks(t, completion, chunks...)
		return completion
	}
	full := complete(2048).body()
	if full.State != requestlog.StateSaved || !strings.Contains(string(full.Data), strings.Repeat(`\u003c`, 60)) {
		t.Fatalf("full body: %+v", full)
	}
	if exact := complete(len(full.Data)).body(); exact.State != requestlog.StateSaved || string(exact.Data) != string(full.Data) {
		t.Fatalf("exact limit: %+v", exact)
	}
	if over := complete(len(full.Data) - 1).body(); over.State != requestlog.StateTooLarge || len(over.Data) != 0 {
		t.Fatalf("exact encoded size beyond limit: %+v", over)
	}
	over := complete(60)
	if !over.tooLarge || over.choices != nil || over.body().State != requestlog.StateTooLarge {
		t.Fatalf("excessive accumulated data was retained: %+v", over)
	}
}

func TestChatLogCompletionRequiresACompleteResult(t *testing.T) {
	for _, chunk := range []string{
		`{"choices":[],"usage":{"total_tokens":2}}`,
		`{"choices":[{"index":0,"delta":"malformed","finish_reason":"stop"}]}`,
		`{"choices":[{"index":null,"delta":{"content":"invalid choice index"}}]}`,
	} {
		completion := newChatLogCompletion(2048)
		observeChatLogChunks(t, completion, chunk)
		if body := completion.body(); body.State != requestlog.StateNoFinal || len(body.Data) != 0 {
			t.Fatalf("body for %s: %+v", chunk, body)
		}
	}
}

func TestChatLogCompletionAllowsMissingFinishReason(t *testing.T) {
	completion := newChatLogCompletion(2048)
	observeChatLogChunks(t, completion, `{"choices":[{"delta":{"content":"done"},"finish_reason":null}]}`)
	body := completion.body()
	const want = `{"choices":[{"finish_reason":null,"index":0,"message":{"content":"done","role":"assistant"}}],"object":"chat.completion"}`
	if body.State != requestlog.StateSaved || string(body.Data) != want {
		t.Fatalf("body: %s, %s", body.State, body.Data)
	}
}
