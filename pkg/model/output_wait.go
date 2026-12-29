package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"time"

	"clara/pkg/util/httputil"
)

// OutputTimeouts applies to a single model attempt. Zero disables that phase.
type OutputTimeouts struct {
	Wait, Idle             time.Duration
	WaitSource, IdleSource string
}

type OutputTimeoutError struct {
	Stage, Source string
	Duration      time.Duration
}

func (e *OutputTimeoutError) Error() string {
	return fmt.Sprintf("Model %s timed out after %s (%s)", e.Stage, e.Duration, e.Source)
}

func (e *OutputTimeoutError) Unwrap() error { return context.DeadlineExceeded }
func (e *OutputTimeoutError) Timeout() bool { return true }

// OutputWatch owns the lifetime of one upstream request, including its body.
type OutputWatch struct {
	ctx      context.Context
	cancel   context.CancelCauseFunc
	limits   OutputTimeouts
	mu       sync.Mutex
	timer    *time.Timer
	deadline time.Time
	stage    string
}

const outputIdle = "output idle"

func (limits OutputTimeouts) Start(parent context.Context) *OutputWatch {
	ctx, cancel := context.WithCancelCause(parent)
	w := &OutputWatch{ctx: ctx, cancel: cancel, limits: limits}
	w.change("connection", true)
	return w
}

func (w *OutputWatch) Context() context.Context { return w.ctx }

func (w *OutputWatch) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timer != nil {
		w.timer.Stop()
	}
	w.cancel(nil)
}

func (w *OutputWatch) Err() error {
	var timeout *OutputTimeoutError
	if errors.As(context.Cause(w.ctx), &timeout) {
		return timeout
	}
	return w.ctx.Err()
}

func (w *OutputWatch) change(stage string, reset bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ctx.Err() != nil || w.stage == outputIdle && stage != outputIdle {
		return
	}
	w.stage = stage
	if !reset {
		return
	}
	d := w.limits.Wait
	if stage == outputIdle {
		d = w.limits.Idle
	}
	if d <= 0 {
		w.deadline = time.Time{}
		if w.timer != nil {
			w.timer.Stop()
		}
		return
	}
	w.deadline = time.Now().Add(d)
	if w.timer == nil {
		w.timer = time.AfterFunc(d, w.expire)
	} else {
		w.timer.Reset(d)
	}
}

func (w *OutputWatch) expire() {
	w.mu.Lock()
	defer w.mu.Unlock()
	// A callback may already be queued when a concurrent write resets the timer.
	if w.ctx.Err() != nil || w.deadline.IsZero() || time.Now().Before(w.deadline) {
		return
	}
	duration, source := w.limits.Wait, w.limits.WaitSource
	if w.stage == outputIdle {
		duration, source = w.limits.Idle, w.limits.IdleSource
	}
	w.cancel(&OutputTimeoutError{Stage: w.stage, Source: source, Duration: duration})
}

// Uploaded marks new bytes transferred on the current request.
func (w *OutputWatch) Uploaded() { w.change("upload", true) }

// Sent starts a fresh first-output interval after the final upload write.
func (w *OutputWatch) Sent() { w.change("first output", true) }

func (w *OutputWatch) HTTPContext() context.Context {
	ctx := httputil.WithProxyTrace(w.ctx, func() { w.change("proxy CONNECT", false) })
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		ConnectStart:      func(_, _ string) { w.change("connection", false) },
		TLSHandshakeStart: func() { w.change("TLS handshake", false) },
		GotConn:           func(httptrace.GotConnInfo) { w.change("upload", false) },
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				w.Sent()
			}
		},
	})
}

func (w *OutputWatch) Request(req *http.Request) *http.Request {
	r := req.WithContext(w.HTTPContext())
	if req.Body != nil && req.Body != http.NoBody {
		r.Body = &uploadBody{ReadCloser: req.Body, watch: w}
	}
	return r
}

type uploadBody struct {
	io.ReadCloser
	watch *OutputWatch
}

func (b *uploadBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.watch.Uploaded()
	}
	return n, err
}

// Body observes both native and converted streams before downstream buffering.
// The optional callback receives complete SSE payloads for accounting.
func (w *OutputWatch) Body(resp *http.Response, observe func([]byte)) io.ReadCloser {
	return &outputBody{ReadCloser: resp.Body, watch: w, observe: observe,
		sse: strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream")}
}

type outputBody struct {
	io.ReadCloser
	watch    *OutputWatch
	observe  func([]byte)
	sse      bool
	pending  bytes.Buffer
	progress jsonOutput
}

func (b *outputBody) Close() error {
	b.watch.Close()
	return b.ReadCloser.Close()
}

func (b *outputBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if cause := b.watch.Err(); cause != nil {
		return 0, cause
	}
	if b.sse {
		b.pending.Write(p[:n])
		for {
			event := NextEvent(&b.pending)
			if event == nil {
				break
			}
			b.event(event)
		}
		if err == io.EOF && b.pending.Len() > 0 {
			b.event(b.pending.Next(b.pending.Len()))
		}
	} else if b.progress.feed(p[:n]) {
		b.watch.change(outputIdle, true)
	}
	return n, err
}

func (b *outputBody) event(event []byte) {
	data, ok := EventData(event)
	if !ok {
		return
	}
	var frame map[string]json.RawMessage
	if json.Unmarshal(data, &frame) == nil && OutputChunk(frame) {
		b.watch.change(outputIdle, true)
	}
	if b.observe != nil {
		b.observe(data)
	}
}

// NextEvent consumes one complete SSE frame, preserving partial frames.
func NextEvent(buffer *bytes.Buffer) []byte {
	data := buffer.Bytes()
	i, size := bytes.Index(data, []byte("\n\n")), 2
	if j := bytes.Index(data, []byte("\r\n\r\n")); j >= 0 && (i < 0 || j < i) {
		i, size = j, 4
	}
	if i < 0 {
		return nil
	}
	return buffer.Next(i + size)
}

// EventData extracts and joins the data fields of one SSE frame.
func EventData(raw []byte) ([]byte, bool) {
	var data []byte
	found := false
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if chunk, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			if found {
				data = append(data, '\n')
			}
			found = true
			data = append(data, bytes.TrimSpace(chunk)...)
		}
	}
	return data, found
}

// OutputChunk reports model-generated content, ignoring status and usage events.
func OutputChunk(frame map[string]json.RawMessage) bool {
	var kind string
	_ = json.Unmarshal(frame["type"], &kind)
	if kind != "" {
		delta := frame["delta"]
		switch kind {
		case "response.output_text.delta", "response.refusal.delta", "response.reasoning_text.delta",
			"response.reasoning_summary_text.delta", "response.function_call_arguments.delta",
			"response.custom_tool_call_input.delta", "response.audio.delta", "response.audio_transcript.delta",
			"response.output_audio.delta", "response.output_audio_transcript.delta":
			return len(delta) > 2 && delta[0] == '"'
		}
		return false
	}
	var choices []struct {
		Delta struct {
			Content, Reasoning, Refusal string
			ReasoningContent            string                                 `json:"reasoning_content"`
			ReasoningDetails            []struct{ Text, Summary, Data string } `json:"reasoning_details"`
			Audio                       struct{ Data, Transcript string }
			FunctionCall                struct{ Arguments string } `json:"function_call"`
			ToolCalls                   []struct {
				Function struct{ Arguments string }
				Custom   struct{ Input string }
			} `json:"tool_calls"`
		}
	}
	if json.Unmarshal(frame["choices"], &choices) != nil {
		return false
	}
	for _, choice := range choices {
		delta := choice.Delta
		if delta.Content != "" || delta.Reasoning != "" || delta.ReasoningContent != "" ||
			delta.Refusal != "" || delta.Audio.Data != "" || delta.Audio.Transcript != "" || delta.FunctionCall.Arguments != "" {
			return true
		}
		for _, part := range delta.ReasoningDetails {
			if part.Text != "" || part.Summary != "" || part.Data != "" {
				return true
			}
		}
		for _, tool := range delta.ToolCalls {
			if tool.Function.Arguments != "" || tool.Custom.Input != "" {
				return true
			}
		}
	}
	return false
}
