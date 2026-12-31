//go:build unix

package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestCompactionSteeringPTY(t *testing.T) {
	release := make(chan struct{})
	var turns atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		var request struct{ Stream bool }
		if err != nil || json.Unmarshal(body, &request) != nil {
			t.Error("invalid completion request")
			return
		}
		if !request.Stream {
			select {
			case <-r.Context().Done():
				return
			case <-release:
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"summary","choices":[{"message":{"role":"assistant","content":"Earlier discussion."},"finish_reason":"stop"}]}`)
			return
		}
		n := turns.Add(1)
		if n == 3 {
			text := string(body)
			first, second := strings.Index(text, "queued-first"), strings.Index(text, "queued-second")
			if first < 0 || second <= first || strings.Contains(text, "still-editing") {
				t.Error("queued messages missing, reordered or mixed with the draft")
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: "+`{"id":"reply","choices":[{"index":0,"delta":{"content":"Reply %d."},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n", n)
	}))
	t.Cleanup(server.Close)
	t.Setenv("CLARA_CODE_ENDPOINT", server.URL+"/v1")
	t.Setenv("CLARA_CODE_PROTOCOL", "completions")
	t.Setenv("CLARA_CODE_MODEL", "fixture")
	t.Setenv("CLARA_CODE_API_KEY", "fixture")
	t.Setenv("NO_COLOR", "1")
	p := startConfiguredPTY(t, t.TempDir(), "--cwd", t.TempDir())
	p.await(t, 0, "Ready")
	send := func(keys, expect string) {
		t.Helper()
		mark := len(p.output())
		p.send(t, keys)
		p.await(t, mark, expect)
	}
	for i, text := range []string{"old prompt", "recent prompt"} {
		mark := len(p.output())
		send(text+"\r", fmt.Sprintf("Reply %d.", i+1))
		p.await(t, mark, "Ready")
	}
	send("/compact\r", "Compacting context")
	send("withdraw-on-cancel\r", "Pending steering #1 · withdraw-on-cancel")
	send("\x1b", "Conversation interrupted")
	send("\x15/compact\r", "Compacting context")
	send("queued-first\r", "Pending steering #1 · queued-first")
	send("queued-second\r", "Pending steering #2 · queued-second")
	send("still-editing", "❯ still-editing")
	if turns.Load() != 2 {
		t.Fatal("sent a prompt during compaction")
	}
	mark := len(p.output())
	close(release)
	p.await(t, mark, "Context compacted")
	p.await(t, mark, "Reply 3.")
	p.await(t, mark, "❯ still-editing")
	if turns.Load() != 3 {
		t.Fatal("expected one turn for both queued prompts")
	}
}

func TestTranscriptMarkersInTmux(t *testing.T) {
	call := startTmux(t, t.TempDir(), "--demo", "--cwd", t.TempDir())
	const compacted = "· Context compacted\n"
	const forked = "Forked from timeline source"
	const childResponse = "Demo response: timeline child"
	await := func(label string, accept func(string) bool) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		var history string
		for time.Now().Before(deadline) {
			history = call("capture-pane", "-p", "-S", "-", "-t", "cursor")
			if accept(history) && strings.Contains(call("capture-pane", "-p", "-t", "cursor"), "Ready") {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("did not see %s in the transcript:\n%s", label, history)
	}
	submit := func(text string) {
		call("send-keys", "-t", "cursor", "-l", text)
		call("send-keys", "-t", "cursor", "Enter")
	}
	await("initial composer", func(string) bool { return true })
	for _, prompt := range []string{"timeline source", "timeline second"} {
		submit(prompt)
		await(prompt, func(history string) bool { return strings.Contains(history, "Demo response: "+prompt) })
	}
	submit("/compact")
	await("compaction marker", func(history string) bool { return strings.Contains(history, compacted) })
	submit("/fork")
	await("fork divider", func(history string) bool { return strings.Contains(history, forked) })
	submit("timeline child")
	await("child reply", func(history string) bool { return strings.Contains(history, childResponse) })

	call("resize-window", "-t", "cursor", "-x", "38", "-y", "14")
	call("send-keys", "-t", "cursor", "-l", "ni hao")
	call("send-keys", "-t", "cursor", "Left", "Left", "Left")
	await("ordered markers in scrollback and the resized composer cursor", func(history string) bool {
		last := -1
		for _, line := range []string{"Demo response: timeline second", compacted, forked, childResponse} {
			at := strings.Index(history, line)
			if at <= last || strings.Count(history, line) != 1 {
				return false
			}
			last = at
		}
		for line := range strings.SplitSeq(history, "\n") {
			if strings.Contains(line, forked) && utf8.RuneCountInString(line) != 38 {
				return false
			}
		}
		var cursor tmuxCursor
		report := call("display-message", "-p", "-t", "cursor", "#{cursor_x} #{cursor_y} #{cursor_flag}")
		if _, err := fmt.Sscanf(report, "%d %d %d", &cursor.x, &cursor.y, &cursor.visible); err != nil {
			t.Fatal(err)
		}
		visible := strings.Split(call("capture-pane", "-p", "-t", "cursor"), "\n")
		return cursor.visible == 1 && cursor.x == 5 && cursor.y < len(visible) && strings.HasPrefix(visible[cursor.y], "❯ ni hao")
	})
}
