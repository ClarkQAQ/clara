package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestOutputWaitUploadFirstOutputAndIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := OutputTimeouts{Wait: 10 * time.Minute, Idle: time.Minute, WaitSource: "provider", IdleSource: "model"}
		w := limits.Start(t.Context())
		defer w.Close()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://fixture.invalid", strings.NewReader("abc"))
		if err != nil {
			t.Fatal(err)
		}
		req = w.Request(req)
		defer req.Body.Close()
		for range 3 {
			time.Sleep(9 * time.Minute)
			if _, err := req.Body.Read(make([]byte, 1)); err != nil || w.Err() != nil {
				t.Fatalf("upload interrupted: %v %v", err, w.Err())
			}
		}
		time.Sleep(9 * time.Minute)
		httptrace.ContextClientTrace(req.Context()).WroteRequest(httptrace.WroteRequestInfo{})
		var input bytes.Buffer
		response := &http.Response{Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(&input)}
		body := w.Body(response, nil)
		defer body.Close()
		read := func(data string) {
			t.Helper()
			input.WriteString(data)
			if _, err := body.Read(make([]byte, input.Len())); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(9 * time.Minute)
		read(": ping\n\ndata:\n\n")
		read("data: {\"type\":\"response.reasoning_text.delta\",\"delta\":\"first\"}\n\n")
		for range 25 {
			time.Sleep(45 * time.Second)
			read("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"function\":{\"arguments\":\"{}\"}}]}}]}\n\n")
		}
		time.Sleep(40 * time.Second)
		read("data: {\"choices\":[{\"delta\":{\"content\":\"\"}}]}\n\n")
		time.Sleep(20 * time.Second)
		synctest.Wait()
		var timeout *OutputTimeoutError
		if !errors.As(w.Err(), &timeout) || timeout.Stage != outputIdle || timeout.Duration != time.Minute || timeout.Source != "model" {
			t.Fatalf("timeout: %v", w.Err())
		}
	})
}

func TestOutputWaitDisabledAndCancellation(t *testing.T) {
	for _, wait := range []time.Duration{0, time.Minute} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			w := (OutputTimeouts{Wait: wait}).Start(ctx)
			defer w.Close()
			if wait > 0 {
				w.change(outputIdle, true)
			}
			time.Sleep(24 * time.Hour)
			synctest.Wait()
			if w.Err() != nil {
				t.Fatal(w.Err())
			}
			cancel()
			if !errors.Is(w.Err(), context.Canceled) {
				t.Fatal(w.Err())
			}
		})
	}
}

func TestOutputChunk(t *testing.T) {
	for frame, want := range map[string]bool{
		`{"choices":[{"delta":{"audio":{"data":"YQ=="}}}]}`:                                 true,
		`{"choices":[{"delta":{"reasoning_details":[{"type":"text","text":"thinking"}]}}]}`: true,
		`{"choices":[{"delta":{"reasoning_details":[{}]}}]}`:                                false,
		`{"choices":[{"delta":{"content":null,"role":"assistant"}}]}`:                       false,
		`{"type":"response.ping.delta","delta":"still alive"}`:                              false,
		`{"type":"response.created","response":{"id":"r"}}`:                                 false,
		`{"type":"response.function_call_arguments.delta","delta":"{"}`:                     true,
		`{"type":"response.audio.delta","delta":"YQ=="}`:                                    true,
		`{"type":"response.output_text.delta","delta":""}`:                                  false,
	} {
		var event map[string]json.RawMessage
		if json.Unmarshal([]byte(frame), &event) != nil || OutputChunk(event) != want {
			t.Errorf("want %v for %s", want, frame)
		}
	}
}

func TestJSONOutputAcrossReads(t *testing.T) {
	var tracker jsonOutput
	for _, chunk := range []struct {
		text   string
		output bool
	}{
		{`{"id":"abc","output":[{"type":"function_call","name":"fn","argu`, false},
		{`ments":"`, false}, {`{\`, true}, {`"key\":1}`, true},
		{`"},{"type":"message","content":[{"type":"output_text","text":""}]}]}`, false},
		{`{"choices":[{"message":{"role":"assistant","content":"he`, true},
		{`llo`, true}, {`","reasoning_content":"`, false},
		{`x","audio":{"data":"YQ=="}}`, true}, {`}]}`, false},
	} {
		if got := tracker.feed([]byte(chunk.text)); got != chunk.output {
			t.Errorf("chunk %q: got %v", chunk.text, got)
		}
	}
}
