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
			for _, delta := range []string{
				`{"reasoning_content":"First thought.\n\nSecond thought.\nFurther detail."}`,
				`{"content":"Before the command.","tool_calls":[{"index":0,"id":"script","type":"function","function":{"name":"codemode","arguments":""}}]}`,
			} {
				fmt.Fprintf(w, "data: "+`{"id":"steps","choices":[{"index":0,"delta":%s}]}`+"\n\n", delta)
				if continueStream == nil {
					continue
				}
				w.(http.Flusher).Flush()
				select {
				case <-continueStream:
				case <-r.Context().Done():
					return
				}
			}
			code := `await tools.shell({command:"printf 'live%s\\n' FIRST; while [ ! -f gate ]; do sleep 0.04; done; i=1; while [ $i -le 1100 ]; do printf 'line%s%04d\\n' - $i; i=$((i+1)); done; printf 'step%s\\n' 1 2 3 4 5 6 7 8 9 10 11",timeout:15}); return "short" + " result"`
			fmt.Fprintf(w, "data: "+`{"id":"steps","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", scriptArguments(code))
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

func assertMainScreen(t *testing.T, output string) {
	t.Helper()
	for _, sequence := range []string{"\x1b[?47", "\x1b[?1047", "\x1b[?1049"} {
		if strings.Contains(output, sequence) {
			t.Fatalf("unexpected alternate screen sequence %q", sequence)
		}
	}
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
	p.await(t, mark, "\x1b[?25l")
	p.await(t, mark, "First thought.")
	p.await(t, mark, "liveFIRST")
	p.await(t, mark, "Page 1/1")
	if err := os.WriteFile(filepath.Join(cwd, "gate"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(6 * time.Second)
	for requests.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if requests.Load() != 2 {
		t.Fatal("background turn stalled while reading history")
	}
	frozen := p.output()[mark:]
	for _, hidden := range []string{"line-1100", "step11", "short result", "All recorded."} {
		if strings.Contains(frozen, hidden) {
			t.Fatalf("history changed during background execution: %q", frozen)
		}
	}
	mark += len(frozen)
	p.send(t, "\x1b")
	p.await(t, mark, "\x1b[?25h")
	p.await(t, mark, "All recorded.")
	p.await(t, mark, "● Tools(await tools.shell(")
	p.await(t, mark, "  └ short result")
	mark = len(p.output())
	p.send(t, "\x0f")
	p.await(t, mark, "\x1b[?25l")
	p.await(t, mark, "line-0200")
	p.await(t, mark, "step11")
	p.await(t, mark, "All recorded.")
	p.await(t, mark, "Page 2/2")
	mark = len(p.output())
	p.send(t, "\x0f")
	p.await(t, mark, "\x1b[?25h")
	p.await(t, mark, "Ready")
	assertMainScreen(t, p.output())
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
	continueStream := make(chan struct{}, 1)
	requests := scriptStepsServer(t, continueStream)
	cwd := t.TempDir()
	const pageLines, total = 200, 6
	call := startTmux(t, t.TempDir(), "--cwd", cwd, "-c", "tui.expand_steps=true", "-c", "tui.prompt_suggestions=false", "-c", fmt.Sprintf("tui.pager_lines=%d", pageLines))
	withScrollback := func() string {
		return call("capture-pane", "-p", "-S", "-", "-t", "cursor")
	}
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
		for _, hidden := range []string{"Ctrl+O", "┌ Tools", "│ shell ", "    shell ", "liveFIRST", "line-", "step11"} {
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
	continueStream <- struct{}{}
	wait("Before the command.")
	generating := wait("(esc to interrupt)")
	checkHidden(generating)
	if strings.Contains(generating, "Tools(") || strings.Count(generating, "(esc to interrupt)") != 1 ||
		!strings.Contains(generating, "(esc to interrupt)\n\n──") {
		t.Fatalf("unexpected activity before script execution:\n%s", generating)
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
	screen := withScrollback()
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
	screen = wait("Page ")
	footer := strings.TrimSuffix(screen, "\n")
	footer = footer[strings.LastIndexByte(footer, '\n')+1:]
	for _, part := range []string{"←", "→", "Esc", fmt.Sprintf("Page %d/%d", total, total)} {
		if !strings.Contains(footer, part) {
			t.Fatalf("missing %q in history footer: %s", part, footer)
		}
	}
	if state := call("display-message", "-p", "-t", "cursor", "#{alternate_on} #{cursor_flag}"); strings.TrimSpace(state) != "0 0" ||
		!strings.Contains(screen, "All recorded.") || strings.Contains(screen, "draft") {
		t.Fatalf("expected read-only history on the main screen with a hidden cursor, got %q:\n%s", state, screen)
	}
	lastPageWithScrollback := withScrollback()
	if strings.Contains(screen, "line-1000") || !strings.Contains(lastPageWithScrollback, "line-1000") {
		t.Fatal("expected line-1000 above the visible pane in native scrollback")
	}
	call("copy-mode", "-u", "-t", "cursor")
	if pos := strings.TrimSpace(call("display-message", "-p", "-t", "cursor", "#{scroll_position}")); pos == "" || pos == "0" {
		t.Fatal("tmux could not scroll up within the current page")
	}
	call("send-keys", "-X", "-t", "cursor", "cancel")
	call("send-keys", "-t", "cursor", "C-u", "C-k", "/exit", "Enter", "Left")
	wait(fmt.Sprintf("Page %d/%d", total-1, total))
	call("send-keys", "-t", "cursor", "Home")
	var history strings.Builder
	for i := 1; i <= total; i++ {
		if i > 1 {
			call("send-keys", "-t", "cursor", "Right")
		}
		wait(fmt.Sprintf("Page %d/%d", i, total))
		screen = strings.TrimSuffix(withScrollback(), "\n")
		if lines := strings.Count(screen, "\n"); lines > pageLines || i > 1 && lines != pageLines {
			t.Fatalf("page %d has %d rows excluding footer, configured for %d", i, lines, pageLines)
		}
		history.WriteString(screen[:strings.LastIndexByte(screen, '\n')+1])
	}
	screen = history.String()
	if strings.Count(screen, "line-") != 1100 || strings.Contains(screen, "/exit") || strings.Contains(screen, "draft") {
		t.Fatalf("incomplete or edited history, found %d output lines", strings.Count(screen, "line-"))
	}
	remaining := screen
	for i := 1; i <= 1100; i++ {
		line := fmt.Sprintf("line-%04d", i)
		_, after, found := strings.Cut(remaining, line)
		if !found {
			t.Fatalf("missing or out-of-order %s in paged history", line)
		}
		remaining = after
	}
	for _, part := range []string{full, "Before the command.", "● Tools(await tools.shell(", "    shell ", "      └ liveFIRST", "step11", "  └ short result", "Steer-here", "All recorded."} {
		if strings.Count(screen, part) != 1 {
			t.Fatalf("missing or repeated %q in paged history", part)
		}
	}
	call("send-keys", "-t", "cursor", "Home")
	wait(fmt.Sprintf("Page 1/%d", total))
	call("send-keys", "-t", "cursor", "End")
	wait(fmt.Sprintf("Page %d/%d", total, total))
	if withScrollback() != lastPageWithScrollback {
		t.Fatal("paging changed the frozen last page or retained output from previous pages")
	}
	call("send-keys", "-t", "cursor", "C-o", "!")
	wait("draf!t")
	if state := call("display-message", "-p", "-t", "cursor", "#{alternate_on} #{cursor_flag}"); strings.TrimSpace(state) != "0 1" {
		t.Fatalf("composer cursor not restored on the main screen: %q", state)
	}
	screen = withScrollback()
	checkPreview(screen)
	for _, part := range []string{"Before the command.", "Steer-here", "All recorded."} {
		if strings.Count(screen, part) != 1 {
			t.Fatalf("missing or repeated %q after closing paged history:\n%s", part, screen)
		}
	}
	if requests.Load() != 2 {
		t.Fatalf("got %d model requests", requests.Load())
	}
}
