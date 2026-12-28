package queuefixture

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const Start = "queue-probe-start"
const Script = `return ["queue-probe", "ready"].join("-")`

var marker = regexp.MustCompile(`queue-probe-[a-z]+`)

type Probe struct {
	Protocol         string
	tool             bool
	entered, release chan struct{}
	requests         atomic.Int32
	want             []string
}

func Cases(t *testing.T, run func(*testing.T, context.Context, *Probe)) {
	t.Helper()
	for _, protocol := range []string{"completions", "responses"} {
		for _, boundary := range []string{"tool", "final"} {
			t.Run(protocol+"/"+boundary, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				p := &Probe{
					Protocol: protocol, tool: boundary == "tool",
					entered: make(chan struct{}), release: make(chan struct{}),
					want: []string{"start", "start done a b c d"},
				}
				if p.tool {
					p.want = []string{"start", "start ready b c", "start ready b c done a d"}
				}
				run(t, ctx, p)
				if n := p.requests.Load(); int(n) != len(p.want) {
					t.Fatalf("got %d requests, want %d", n, len(p.want))
				}
			})
		}
	}
}

// Submit during the first model request, before its tool call or final answer.
func (p *Probe) Queue(t *testing.T, ctx context.Context, submit func(text string, follow bool), withdrawLast func()) {
	t.Helper()
	defer close(p.release)
	select {
	case <-p.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for _, suffix := range []string{"a", "b", "c", "d", "withdrawn"} {
		submit("queue-probe-"+suffix, suffix == "a" || suffix == "d")
	}
	withdrawLast()
}

func (p *Probe) ToolStep(t *testing.T, r *http.Request) bool {
	t.Helper()
	step := p.requests.Add(1)
	var request struct {
		Input    []json.RawMessage
		Messages []json.RawMessage
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		t.Error(err)
	}
	var markers []string
	for _, raw := range append(request.Input, request.Messages...) {
		var item struct{ Role, Type string }
		if err := json.Unmarshal(raw, &item); err != nil {
			t.Error(err)
			continue
		}
		s := string(raw)
		switch {
		case item.Role == "assistant" && strings.Contains(s, "Done."):
			markers = append(markers, "done")
		case item.Role == "tool" || item.Type == "function_call_output":
			if strings.Contains(s, "queue-probe-ready") {
				markers = append(markers, "ready")
			}
		case item.Role == "user":
			matches := marker.FindAllString(s, -1)
			if len(matches) > 1 {
				t.Errorf("multiple submissions in one message: %v", matches)
			}
			for _, m := range matches {
				markers = append(markers, strings.TrimPrefix(m, "queue-probe-"))
			}
		default:
			if marker.MatchString(s) {
				t.Errorf("queued text in %s/%s", item.Role, item.Type)
			}
		}
	}
	if int(step) > len(p.want) || strings.Join(markers, " ") != p.want[step-1] {
		t.Errorf("request %d got %v, expected sequence %v", step, markers, p.want)
	}
	if step == 1 {
		close(p.entered)
		select {
		case <-p.release:
		case <-r.Context().Done():
		}
		return p.tool
	}
	return false
}
