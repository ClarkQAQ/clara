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

func scriptStepsServer(t *testing.T, continueStream <-chan struct{}) *atomic.Int32 {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Add(1) == 1 {
			fmt.Fprint(w, "data: "+`{"id":"steps","choices":[{"index":0,"delta":{"reasoning_content":"First thought.\n\nSecond thought.\nFurther detail."}}]}`+"\n\n")
			if continueStream != nil {
				w.(http.Flusher).Flush()
				select {
				case <-continueStream:
				case <-r.Context().Done():
					return
				}
			}
			fmt.Fprint(w, "data: "+`{"id":"steps","choices":[{"index":0,"delta":{"content":"Before the command."}}]}`+"\n\n")
			code := `await tools.shell({command:"printf 'live%s\\n' FIRST; while [ ! -f gate ]; do sleep 0.04; done; i=1; while [ $i -le 1100 ]; do printf 'line%s%04d\\n' - $i; i=$((i+1)); done; printf 'step%s\\n' 1 2 3 4 5 6 7 8 9 10 11",timeout:15}); return "short" + " result"`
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
	requests := scriptStepsServer(t, nil)
	cwd := t.TempDir()
	p := startConfiguredPTY(t, t.TempDir(), "--cwd", cwd, "-c", "tui.expand_steps=true", "-c", "tui.prompt_suggestions=false")
	p.await(t, 0, "Ready")
	p.send(t, "Check the steps.\r")
	p.await(t, 0, "liveFIRST")
	mark := len(p.output())
	p.send(t, "\x0f")
	p.await(t, mark, "First thought.")
	p.await(t, mark, "liveFIRST")
	mark = len(p.output())
	p.send(t, "\x0f")
	p.await(t, mark, "liveFIRST")
	if err := os.WriteFile(filepath.Join(cwd, "gate"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	p.await(t, mark, "All recorded.")
	p.await(t, mark, "● Tools(await tools.shell(")
	p.await(t, mark, "  └ short result")
	mark = len(p.output())
	p.send(t, "\x0f")
	p.await(t, mark, "    shell ")
	p.await(t, mark, "step11")
	mark = len(p.output())
	p.send(t, "/run\r")
	p.await(t, mark, "/run steps")
	p.send(t, "st\t\r")
	p.await(t, mark, "Script · await tools.shell")
	p.send(t, "\r")
	p.await(t, mark, "↳ Script · 1 call")
	mark = len(p.output())
	p.send(t, "/run output\r")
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
	continueStream := make(chan struct{})
	requests := scriptStepsServer(t, continueStream)
	cwd := t.TempDir()
	call := startTmux(t, t.TempDir(), "--cwd", cwd, "-c", "tui.expand_steps=true", "-c", "tui.prompt_suggestions=false")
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
	const full = "First thought.\n\n  Second thought.\n  Further detail."
	checkHidden := func(screen string) {
		t.Helper()
		for _, hidden := range []string{"First thought.", "Second thought.", "Further detail."} {
			if strings.Contains(screen, hidden) {
				t.Fatalf("reasoning left in compact transcript:\n%s", screen)
			}
		}
	}
	checkPreview := func(screen string) {
		t.Helper()
		checkHidden(screen)
		if strings.Count(screen, "  └ short result") != 1 ||
			strings.Count(screen, "● Tools(await tools.shell(") != 1 || !strings.Contains(screen, "…)\n  1 call") {
			t.Fatalf("missing or repeated preview:\n%s", screen)
		}
		for _, hidden := range []string{"Ctrl+O", "┌ Tools", "│ shell ", "    shell ", "liveFIRST", "step11"} {
			if strings.Contains(screen, hidden) {
				t.Fatalf("unexpected %q in preview:\n%s", hidden, screen)
			}
		}
	}
	wait("Ready")
	call("send-keys", "-t", "cursor", "Inspect", "Enter")
	if live := wait("Further detail."); strings.Contains(live, "First thought.") || strings.Contains(live, "Second thought.") || strings.Contains(live, "Thinking") || strings.Count(live, "(esc to interrupt)") != 1 {
		t.Fatalf("live reasoning was not limited to the latest line:\n%s", live)
	}
	close(continueStream)
	live := wait("  └ liveFIRST")
	if !strings.Contains(live, "Tools(await tools.shell(") || strings.Contains(live, "    shell ") || strings.Contains(live, "Ctrl+O") ||
		strings.Contains(live, "Running Tools") || strings.Count(live, "(esc to interrupt)") != 1 {
		t.Fatalf("unexpected tool details while running:\n%s", live)
	}
	checkHidden(live)
	call("send-keys", "-t", "cursor", "Steer-here", "Enter")
	wait("Pending steering")
	if err := os.WriteFile(filepath.Join(cwd, "gate"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	wait("All recorded.")
	screen := call("capture-pane", "-p", "-S", "-", "-t", "cursor")
	checkPreview(screen)
	if strings.Contains(screen, "Pending steering") || strings.Count(screen, "tools.shell") != 1 || strings.Count(screen, "Steer-here") != 1 {
		t.Fatalf("expanded steps or duplicate steering:\n%s", screen)
	}
	for _, part := range []string{"Before the command.", "● Tools(await tools.shell(", "short result", "Steer-here", "All recorded."} {
		_, after, found := strings.Cut(screen, part)
		if !found {
			t.Fatalf("missing %q after prior content:\n%s", part, screen)
		}
		screen = after
	}
	call("send-keys", "-t", "cursor", "draft", "Left", "C-o")
	wait("step11")
	screen = call("capture-pane", "-p", "-S", "-", "-t", "cursor")
	if strings.Count(screen, "line-") != 1100 {
		t.Fatalf("missing scrollback rows, found %d", strings.Count(screen, "line-"))
	}
	for _, part := range []string{full, "Before the command.", "● Tools(await tools.shell(", "    shell ", "      └ liveFIRST", "line-1100", "step11", "  └ short result", "Steer-here", "All recorded.", "draft"} {
		if strings.Count(screen, part) != 1 {
			t.Fatalf("missing or repeated %q after expansion:\n%s", part, screen)
		}
	}
	call("send-keys", "-t", "cursor", "C-o", "!")
	wait("draf!t")
	screen = call("capture-pane", "-p", "-S", "-", "-t", "cursor")
	checkPreview(screen)
	if requests.Load() != 2 {
		t.Fatalf("got %d model requests", requests.Load())
	}
}
