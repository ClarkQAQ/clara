//go:build unix

package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func scriptStepsServer(t *testing.T) *atomic.Int32 {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Add(1) == 1 {
			fmt.Fprint(w, "data: "+`{"id":"steps","choices":[{"index":0,"delta":{"content":"Before the command."}}]}`+"\n\n")
			code := `return await tools.bash({command:"printf 'live%s\\n' FIRST; while [ ! -f gate ]; do sleep 0.04; done; printf 'step%s\\n' 1 2 3 4 5 6 7 8 9 10 11",timeout:15})`
			fmt.Fprintf(w, "data: "+`{"id":"steps","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"script","type":"function","function":{"name":"codemode","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", scriptArguments(code))
			return
		}
		fmt.Fprint(w, "data: "+`{"id":"final","choices":[{"index":0,"delta":{"content":"All recorded."},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)
	t.Setenv("CLARA_CODE_ENDPOINT", server.URL+"/v1")
	t.Setenv("CLARA_CODE_PROTOCOL", "completions")
	t.Setenv("CLARA_CODE_MODEL", "fixture")
	t.Setenv("CLARA_CODE_API_KEY", "fixture")
	t.Setenv("NO_COLOR", "1")
	return &requests
}

func TestInlineScriptStepsPTY(t *testing.T) {
	requests := scriptStepsServer(t)
	cwd := t.TempDir()
	p := startConfiguredPTY(t, t.TempDir(), "--cwd", cwd, "-c", "tui.expand_steps=true")
	p.await(t, 0, "Ready")
	p.send(t, "Check the steps.\r")
	p.await(t, 0, "liveFIRST")
	mark := len(p.output())
	p.send(t, "\x0f")
	p.await(t, mark, "↳ Code Mode · 1 call ▸")
	mark = len(p.output())
	p.send(t, "\x0f")
	p.await(t, mark, "liveFIRST")
	if err := os.WriteFile(filepath.Join(cwd, "gate"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	p.await(t, mark, "All recorded.")
	p.await(t, mark, "↳ Script · 1 call")
	mark = len(p.output())
	p.send(t, "/steps\r")
	p.await(t, mark, "Script · return await tools.bash")
	p.send(t, "\r")
	p.await(t, mark, "step11")
	mark = len(p.output())
	p.send(t, "/output\r")
	p.await(t, mark, "Command output")
	mark = len(p.output())
	p.send(t, "\r")
	p.await(t, mark, "liveFIRST")
	p.await(t, mark, "y Copy")
	if requests.Load() != 2 {
		t.Fatalf("opening output triggered a request: %d", requests.Load())
	}
}

func TestInlineScriptSteeringInTmux(t *testing.T) {
	requests := scriptStepsServer(t)
	cwd := t.TempDir()
	call := startTmux(t, t.TempDir(), "--cwd", cwd, "-c", "tui.expand_steps=true")
	wait := func(needle string) string {
		t.Helper()
		until := time.Now().Add(8 * time.Second)
		var screen string
		for time.Now().Before(until) {
			screen = call("capture-pane", "-p", "-t", "cursor")
			if strings.Contains(screen, needle) {
				return screen
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("missing %q in %s", needle, screen)
		return ""
	}
	wait("Ready")
	call("send-keys", "-t", "cursor", "Inspect", "Enter")
	wait("liveFIRST")
	call("send-keys", "-t", "cursor", "Steer-here", "Enter")
	wait("Pending steering")
	if err := os.WriteFile(filepath.Join(cwd, "gate"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	wait("All recorded.")
	screen := call("capture-pane", "-p", "-S", "-", "-t", "cursor")
	if strings.Contains(screen, "Pending steering") || strings.Contains(screen, "liveFIRST") || strings.Contains(screen, "step11") || strings.Contains(screen, "tools.bash") || strings.Count(screen, "Steer-here") != 1 {
		t.Fatalf("expanded steps or duplicate steering:\n%s", screen)
	}
	for _, part := range []string{"Before the command.", "↳ Code Mode · 1 script", "Steer-here", "All recorded."} {
		_, after, found := strings.Cut(screen, part)
		if !found {
			t.Fatalf("missing %q after prior content:\n%s", part, screen)
		}
		screen = after
	}
	call("send-keys", "-t", "cursor", "C-o")
	wait("↳ Script · 1 call")
	if requests.Load() != 2 {
		t.Fatalf("got %d model requests", requests.Load())
	}
}
