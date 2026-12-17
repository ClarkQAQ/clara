package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"clara/internal/requestlog"
)

type omitRequestBodies struct{}
type privateResponseToolKey struct{}

func WithoutRequestBodyLogging(ctx context.Context) context.Context {
	return context.WithValue(ctx, omitRequestBodies{}, true)
}

// WithPrivateResponseTool omits the recorded response body when the model calls any of the named tools.
func WithPrivateResponseTool(ctx context.Context, names ...string) context.Context {
	previous, _ := ctx.Value(privateResponseToolKey{}).([]string)
	return context.WithValue(ctx, privateResponseToolKey{}, append(slices.Clone(previous), names...))
}

const speedInterval = 5 * time.Second

type speedWindow struct {
	mu       sync.Mutex
	arrivals []time.Time
	first    int
}

func (w *speedWindow) prune(now time.Time) {
	cutoff := now.Add(-speedInterval)
	for w.first < len(w.arrivals) && !w.arrivals[w.first].After(cutoff) {
		w.first++
	}
	if w.first > 0 && w.first >= len(w.arrivals)/2 {
		w.arrivals = w.arrivals[:copy(w.arrivals, w.arrivals[w.first:])]
		w.first = 0
	}
}

func (w *speedWindow) add(now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.prune(now)
	w.arrivals = append(w.arrivals, now)
}

func (w *speedWindow) rate(now time.Time) float64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.prune(now)
	active := w.arrivals[w.first:]
	count := sort.Search(len(active), func(i int) bool { return active[i].After(now) })
	return float64(count) / speedInterval.Seconds()
}

func (s *Service) LiveRequestSpeeds() map[int64]float64 {
	result := map[int64]float64{}
	now := time.Now()
	s.requestSpeeds.Range(func(key, value any) bool {
		result[key.(int64)] = value.(*speedWindow).rate(now)
		return true
	})
	return result
}

func outputRate(usage *requestlog.Usage, start, end time.Time) *float64 {
	if usage == nil || usage.Output == nil || *usage.Output < 0 || start.IsZero() || !end.After(start) {
		return nil
	}
	rate := float64(*usage.Output) / end.Sub(start).Seconds()
	return &rate
}

type captureWriter struct {
	http.ResponseWriter
	capture *requestlog.Capture
}

func (w captureWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	if err == nil && n == len(data) && !strings.Contains(w.Header().Get("Content-Type"), "text/event-stream") {
		w.capture.Append(data)
	}
	return n, err
}
func (w captureWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func jsonLogBody(data []byte, limit int) requestlog.Body {
	switch {
	case len(data) > limit:
		return requestlog.Body{State: requestlog.StateTooLarge}
	case len(bytes.TrimSpace(data)) == 0:
		return requestlog.Body{State: requestlog.StateEmpty}
	case !utf8.Valid(data) || !json.Valid(data):
		return requestlog.Body{State: requestlog.StateInvalidJSON}
	default:
		return requestlog.Body{State: requestlog.StateSaved, Format: requestlog.JSONFormat, Data: data}
	}
}

func contentChunk(frame map[string]json.RawMessage) bool {
	var kind string
	_ = json.Unmarshal(frame["type"], &kind)
	if kind != "" {
		delta := frame["delta"]
		return strings.HasPrefix(kind, "response.") && strings.HasSuffix(kind, ".delta") &&
			len(delta) > 2 && delta[0] == '"'
	}
	var choices []struct {
		Delta struct {
			Content, Reasoning, Refusal string
			ReasoningContent            string            `json:"reasoning_content"`
			ReasoningDetails            []json.RawMessage `json:"reasoning_details"`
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
		if delta.Content != "" || delta.Reasoning != "" || delta.ReasoningContent != "" || len(delta.ReasoningDetails) > 0 ||
			delta.Refusal != "" || delta.Audio.Data != "" || delta.Audio.Transcript != "" || delta.FunctionCall.Arguments != "" {
			return true
		}
		for _, tool := range delta.ToolCalls {
			if tool.Function.Arguments != "" || tool.Custom.Input != "" {
				return true
			}
		}
	}
	return false
}
