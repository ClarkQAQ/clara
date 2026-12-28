package openai

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func decodeEvents(t *testing.T, payload string) []Event {
	t.Helper()

	response := &http.Response{
		Header: http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:   io.NopCloser(strings.NewReader(payload)),
	}
	decoder := newDecoder(response)
	t.Cleanup(func() { _ = decoder.Close() })

	var events []Event
	for decoder.Next() {
		events = append(events, decoder.Event())
	}
	require.NoError(t, decoder.Err())
	return events
}

func TestDecoderParsesEvents(t *testing.T) {
	t.Parallel()

	t.Run("multiple events", func(t *testing.T) {
		t.Parallel()

		events := decodeEvents(t, "event: message\ndata: {\"a\":1}\n\ndata: [DONE]\n\n")
		require.Len(t, events, 2)
		require.Equal(t, "message", events[0].Type)
		require.JSONEq(t, `{"a":1}`, string(events[0].Data))
		require.Equal(t, "[DONE]", strings.TrimSpace(string(events[1].Data)))
	})

	t.Run("multi line data and comments", func(t *testing.T) {
		t.Parallel()

		events := decodeEvents(t, ": keep-alive\ndata: {\"a\":\ndata: 1}\n\n")
		require.Len(t, events, 1)
		require.JSONEq(t, `{"a":1}`, string(events[0].Data))
	})

	t.Run("carriage returns", func(t *testing.T) {
		t.Parallel()

		events := decodeEvents(t, "data: {\"a\":1}\r\n\r\n")
		require.Len(t, events, 1)
		require.JSONEq(t, `{"a":1}`, string(events[0].Data))
	})

	t.Run("no trailing separator", func(t *testing.T) {
		t.Parallel()

		require.Empty(t, decodeEvents(t, "data: {\"a\":1}"))
	})
}

func TestStreamLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("stops at done", func(t *testing.T) {
		t.Parallel()

		response := &http.Response{
			Header: http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:   io.NopCloser(strings.NewReader("data: {\"id\":\"1\"}\n\ndata: [DONE]\n\ndata: {\"id\":\"2\"}\n\n")),
		}
		stream := newStream[ChatCompletionChunk](response, nil)
		defer stream.Close()

		require.True(t, stream.Next())
		require.Equal(t, "1", stream.Current().ID)
		require.False(t, stream.Next())
		require.NoError(t, stream.Err())
	})

	t.Run("invalid payload ends the stream with an error", func(t *testing.T) {
		t.Parallel()

		response := &http.Response{
			Header: http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:   io.NopCloser(strings.NewReader("data: not-json\n\n")),
		}
		stream := newStream[ChatCompletionChunk](response, nil)
		defer stream.Close()

		require.False(t, stream.Next())
		require.Error(t, stream.Err())
	})

	t.Run("error carried in payload", func(t *testing.T) {
		t.Parallel()

		response := &http.Response{
			Header: http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:   io.NopCloser(strings.NewReader("data: {\"error\":\"nope\"}\n\n")),
		}
		stream := newStream[ChatCompletionChunk](response, nil)
		defer stream.Close()

		require.False(t, stream.Next())
		var streamErr *StreamError
		require.ErrorAs(t, stream.Err(), &streamErr)
	})

	t.Run("request error is reported", func(t *testing.T) {
		t.Parallel()

		stream := newStream[ChatCompletionChunk](nil, io.ErrUnexpectedEOF)
		defer stream.Close()

		require.False(t, stream.Next())
		require.ErrorIs(t, stream.Err(), io.ErrUnexpectedEOF)
	})
}

func TestResponsesDecoderTerminalWithoutSentinel(t *testing.T) {
	const completed = `{"type":"response.completed","response":{"status":"completed","output":[]}}`
	decoder := NewResponsesDecoder(io.NopCloser(strings.NewReader("data: " + completed + "\n\ndata: malformed\n\n")))
	defer decoder.Close()
	require.True(t, decoder.Next())
	require.JSONEq(t, completed, string(decoder.Event().Data))
	require.False(t, decoder.Next())
	require.NoError(t, decoder.Err())

	for _, data := range []string{`{"type":"response.done"}`, `{"type":"response.completed","response":{"status":"incomplete"}}`, `{"type":"response.output_item.done","output_index":-1,"item":{}}`} {
		decoder := NewResponsesDecoder(io.NopCloser(strings.NewReader("data: " + data + "\n\n")))
		require.False(t, decoder.Next())
		require.Error(t, decoder.Err())
		require.NoError(t, decoder.Close())
	}
}

func TestChatStreamRequiresExactSentinel(t *testing.T) {
	for _, end := range []string{"", "data: [DONE] extra\n\n"} {
		response := &http.Response{Body: io.NopCloser(strings.NewReader("data: {\"choices\":[{\"index\":0,\"finish_reason\":\"stop\"}]}\n\n" + end))}
		stream := newStream[ChatCompletionChunk](response, nil)
		require.True(t, stream.Next())
		require.False(t, stream.Next())
		require.Error(t, stream.Err())
	}
}

func TestResponseEventsMatchCompactedOutputByID(t *testing.T) {
	const message = `{"type":"message","id":"msg","content":[],"phase":"final_answer"}`
	const reasoning = `{"type":"reasoning","id":"rs","summary":[],"encrypted_content":"opaque"}`
	for _, tc := range []struct {
		name           string
		done           map[int]string
		terminal, want string
	}{
		{"omitted reasoning", map[int]string{0: reasoning, 1: message}, `[{"id":"msg","type":"message"}]`, "[" + reasoning + "," + message + "]"},
		{"message only", map[int]string{1: message}, `[{"id":"msg","type":"message"}]`, "[" + message + "]"},
		{"unresolved gap", map[int]string{2: message}, "[" + reasoning + "]", ""},
		{"missing ID gap", map[int]string{2: `{"type":"message","content":[]}`}, `[{"type":"message"}]`, ""},
		{"conflicting ID", map[int]string{0: reasoning}, "[" + message + "]", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var events ResponseEvents
			for index, item := range tc.done {
				rawIndex, err := json.Marshal(index)
				require.NoError(t, err)
				require.NoError(t, events.Observe(fields{"type": json.RawMessage(`"response.output_item.done"`), "output_index": rawIndex, "item": json.RawMessage(item)}))
			}
			frame := fields{"type": json.RawMessage(`"response.completed"`), "response": json.RawMessage(`{"output":` + tc.terminal + "}")}
			err := events.Observe(frame)
			if tc.want == "" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.JSONEq(t, `{"status":"completed","output":`+tc.want+"}", string(frame["response"]))
		})
	}
}
