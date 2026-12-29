//go:build unix

package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBackgroundTerminalsInTmux(t *testing.T) {
	isolateTerminalHosts(t)
	home, cwd := t.TempDir(), t.TempDir()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		tool := func(index int, id, name string, args map[string]any) map[string]any {
			encoded, _ := json.Marshal(args)
			return map[string]any{"index": index, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(encoded)}}
		}
		var delta map[string]any
		finish := "stop"
		switch requests.Add(1) {
		case 1:
			delta = map[string]any{"tool_calls": []any{tool(0, "start", "codemode", map[string]any{"code": `
await tools.clara__terminal__open({name:"build",command:"printf '%s%s\\n' first -marker; read value; echo received-$value",wait:"none"})
return await tools.clara__terminal__open({name:"watch",command:"printf '%s%s\\n' second -marker",wait:"none"})`})}}
			finish = "tool_calls"
		case 2:
			delta = map[string]any{"content": "Background jobs started."}
		case 3:
			delta = map[string]any{"tool_calls": []any{tool(0, "wait", "codemode", map[string]any{"code": `return await tools.clara__terminal__read({window:"watch",match:"end-of-background-wait",timeout:45})`})}}
			finish = "tool_calls"
		default:
			delta = map[string]any{"content": "Finished."}
		}
		encoded, _ := json.Marshal(map[string]any{"id": "background-fixture", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", encoded)
	}))
	t.Cleanup(server.Close)
	t.Setenv("CLARA_CODE_ENDPOINT", server.URL+"/v1")
	t.Setenv("CLARA_CODE_PROTOCOL", "completions")
	t.Setenv("CLARA_CODE_MODEL", "background-fixture")
	t.Setenv("CLARA_CODE_API_KEY", "fixture")
	call := startTmux(t, home, "--cwd", cwd, "-c", "tui.prompt_suggestions=false")
	call("resize-window", "-t", "cursor", "-x", "100", "-y", "32")
	await := func(label string, predicate func(string) bool) string {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		var text string
		for time.Now().Before(deadline) {
			text = call("capture-pane", "-p", "-t", "cursor")
			if predicate(text) {
				return text
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("%s:\n%s", label, text)
		return ""
	}
	send := func(text string) {
		call("send-keys", "-t", "cursor", "-l", text)
		call("send-keys", "-t", "cursor", "Enter")
	}
	checkCursor := func() {
		t.Helper()
		var cursor tmuxCursor
		if _, err := fmt.Sscanf(call("display-message", "-p", "-t", "cursor", "#{cursor_x} #{cursor_y} #{cursor_flag}"), "%d %d %d", &cursor.x, &cursor.y, &cursor.visible); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(call("capture-pane", "-p", "-t", "cursor"), "\n")
		if cursor.x != 2 || cursor.visible != 1 || promptTip(lines[cursor.y]) == "" || cursor.y < 2 || strings.TrimSpace(lines[cursor.y-2]) != "" {
			t.Fatalf("background footer displaced cursor or gap: %+v\n%s", cursor, strings.Join(lines, "\n"))
		}
	}
	await("startup", func(text string) bool { return strings.Contains(text, "Ready") })
	send("start background probes")
	await("two running terminals", func(text string) bool {
		return strings.Contains(text, "2 terminal windows · /terminal to view") && strings.Contains(text, "Ready")
	})
	checkCursor()
	send("/terminal list")
	await("agent windows", func(text string) bool {
		return strings.Contains(text, "#1 build · running") && strings.Contains(text, "#2 watch · running") && strings.Contains(text, "agent")
	})
	send("/terminal attach build")
	await("attached to agent", func(text string) bool {
		return strings.Contains(text, "Ctrl+] detach") && strings.Contains(text, "first-marker")
	})
	send("human-input")
	await("user input reached shell", func(text string) bool { return strings.Contains(text, "received-human-input") })
	for _, width := range []string{"58", "100"} {
		call("resize-window", "-t", "cursor", "-x", width, "-y", "32")
		await("resized window", func(text string) bool { return strings.Contains(text, width+"×30") })
		send("stty size")
		await("resized terminal", func(text string) bool { return strings.Contains(text, "30 "+width) })
	}
	call("send-keys", "-t", "cursor", "-H", "1d")
	await("detached", func(text string) bool { return strings.Contains(text, "Ready") })
	checkCursor()
	if requests.Load() != 2 {
		t.Fatalf("terminal interaction started an Agent turn: %d", requests.Load())
	}
	send("wait for second background probe")
	await("waiting", func(text string) bool {
		return requests.Load() == 3 && strings.Contains(text, "Tools(return await tools.clara__terminal__read(") &&
			strings.Count(text, "(esc to interrupt)") == 1 && !strings.Contains(text, "Running Tools")
	})
	call("send-keys", "-t", "cursor", "Escape")
	await("Esc retains windows", func(text string) bool {
		return strings.Contains(text, "2 terminal windows") && strings.Contains(text, "Ready")
	})
	call("send-keys", "-t", "cursor", "C-u")
	send("/terminal capture watch")
	await("captured output", func(text string) bool { return strings.Contains(text, "second-marker") })
	send("/terminal close watch")
	await("one window", func(text string) bool {
		return strings.Contains(text, "Closed terminal #2") && strings.Contains(text, "1 terminal window")
	})
	send("/terminal close-all")
	await("closed", func(text string) bool {
		return strings.Contains(text, "Terminal windows stopped") && !strings.Contains(text, "/terminal to view")
	})
	checkCursor()
	send("/terminal")
	await("no windows", func(text string) bool { return strings.Contains(text, "No terminal windows") })
	if requests.Load() != 3 {
		t.Fatalf("terminal operations started an Agent turn: %d", requests.Load())
	}
}
