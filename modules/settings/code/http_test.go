package setting

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/pkg/model"
)

func TestStreamIdleTimeoutAndRequestTimeout(t *testing.T) {
	for _, first := range []bool{true, false} {
		t.Run(fmt.Sprint(first), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if !first {
					_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"first\"}}]}\n\n")
				}
				for {
					_, _ = io.WriteString(w, ":ping\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"\"}}]}\n\n")
					w.(http.Flusher).Flush()
					select {
					case <-r.Context().Done():
						return
					case <-time.After(10 * time.Millisecond):
					}
				}
			}))
			defer server.Close()
			client := requestClient{timeout: time.Second, idle: 70 * time.Millisecond}
			stage := "output idle"
			if first {
				client.timeout = 70 * time.Millisecond
				client.idle = time.Second
				stage = "first output"
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			_, err = io.Copy(io.Discard, resp.Body)
			var timeout *model.OutputTimeoutError
			if !errors.As(err, &timeout) || timeout.Stage != stage {
				t.Fatalf("want %q, got %v", stage, err)
			}
		})
	}
}

func TestCodeModelWait(t *testing.T) {
	delay := 80 * time.Millisecond
	if os.Getenv("CLARA_TEST_SLOW_MODEL") == "1" {
		delay = 70 * time.Second
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl_test","object":"chat.completion","model":"fixture","choices":[{"index":0,"message":{"role":"assistant","content":"first attempt"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	cfg := Config{DefaultModel: "fixture", ModelProvider: "direct", Providers: map[string]Provider{
		"direct": {BaseURL: server.URL + "/v1", WireAPI: "completions", APIKey: "fixture", RequestTimeoutMS: new(600000), StreamIdleTimeoutMS: new(20)},
	}}
	factory, err := cfg.Factory()
	if err != nil {
		t.Fatal(err)
	}
	lm, err := factory(t.Context(), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	response, err := lm.Generate(t.Context(), model.Call{Prompt: []model.Message{model.NewUserMessage("probe")}})
	if err != nil || response == nil || !strings.Contains(response.Content.Text(), "first attempt") || calls.Load() != 1 {
		t.Fatalf("response %v, err %v, calls %d", response, err, calls.Load())
	}
}

func TestModelWaitInheritance(t *testing.T) {
	p := Provider{RequestTimeoutMS: new(5000), StreamIdleTimeoutMS: new(1000), Models: map[string]Model{
		"both":   {RequestTimeoutMS: new(3000), StreamIdleTimeoutMS: new(250)},
		"wait":   {RequestTimeoutMS: new(3000)},
		"idle":   {StreamIdleTimeoutMS: new(700)},
		"zero":   {RequestTimeoutMS: new(0)},
		"noIdle": {StreamIdleTimeoutMS: new(0)},
	}}
	for name, want := range map[string][2]time.Duration{
		"default": {5000, 1000}, "wait": {3000, 3000}, "idle": {5000, 700}, "both": {3000, 250}, "zero": {0, 0}, "noIdle": {5000, 0},
	} {
		got := p.requestClient(name)
		if got.timeout != want[0]*time.Millisecond || got.idle != want[1]*time.Millisecond {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
