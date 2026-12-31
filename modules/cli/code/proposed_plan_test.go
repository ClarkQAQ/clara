//go:build unix

package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"

	"clara/internal/selected/coding/code"
	session "clara/internal/selected/coding/code/store"
	"github.com/creack/pty"
)

func TestPlanImplementationPTY(t *testing.T) {
	for _, tc := range []struct {
		name            string
		fresh, keepMode bool
	}{
		{"keep context", false, false},
		{"fresh context", true, false},
		{"keep plan mode", false, true},
		{"fresh context in plan mode", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan string, 8)
			finishFirst := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				select {
				case requests <- string(body):
				case <-r.Context().Done():
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				flush := w.(http.Flusher)
				send := func(text string) {
					chunk, _ := json.Marshal(map[string]any{
						"id": "plan", "choices": []any{map[string]any{"index": 0, "delta": map[string]string{"content": text}}},
					})
					fmt.Fprintf(w, "data: %s\n\n", chunk)
					flush.Flush()
				}
				switch {
				case strings.Contains(string(body), "Check follow-up mode"):
					send("Follow-up received.")
				case strings.Contains(string(body), "fixture_plan_completion") && strings.Contains(string(body), `"role":"tool"`):
					send("Implementation started.")
				case strings.Contains(string(body), "Please implement the plan."):
					fmt.Fprint(w, "data: "+`{"id":"plan","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"fixture_plan_completion","type":"function","function":{"name":"codemode","arguments":"{\"code\":\"return await tools.clara__plan__update({\\\"outcome\\\":\\\"completed\\\",\\\"summary\\\":\\\"Verification passed\\\",\\\"plan\\\":[{\\\"step\\\":\\\"Run verification\\\",\\\"status\\\":\\\"completed\\\"}]})\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
					flush.Flush()
					return
				case strings.Contains(string(body), "Refine the approach"):
					send("<proposed_plan>\n# Revised plan\n\n- Run verification.\n</proposed_plan>")
				default:
					send("Planning preface.\n\n<proposed_")
					send("plan>\n# Example plan\n\n```markdown\n# Target\n\n```sh\ngo test ./...\n```\n\n```sh\ngo vet ./...\n```\n```\n\n- Verify `go test`.\n</proposed_")
					select {
					case <-finishFirst:
					case <-r.Context().Done():
						return
					}
					send("plan>")
				}
				fmt.Fprint(w, "data: "+`{"id":"plan","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
				flush.Flush()
			}))
			t.Cleanup(server.Close)
			t.Setenv("CLARA_CODE_ENDPOINT", server.URL+"/v1")
			t.Setenv("CLARA_CODE_PROTOCOL", "completions")
			t.Setenv("CLARA_CODE_MODEL", "fixture")
			t.Setenv("CLARA_CODE_API_KEY", "fixture")
			home, cwd := t.TempDir(), t.TempDir()
			space, err := coding.ResolveWorkspace(cwd)
			if err != nil {
				t.Fatal(err)
			}
			nextRequest := func() string {
				t.Helper()
				select {
				case request := <-requests:
					return request
				case <-time.After(6 * time.Second):
					t.Fatal("model request did not arrive")
					return ""
				}
			}

			args := []string{"--cwd", cwd, "-c", "tui.prompt_suggestions=false"}
			if tc.keepMode {
				args = append(args, "-c", "disable_plan_mode_on_approval=false")
			}
			p := startConfiguredPTY(t, home, args...)
			p.await(t, 0, "Ready")
			p.await(t, 0, "Plan mode (Shift+Tab to cycle)")
			p.send(t, "Original planning context\r")
			planRequest := nextRequest()
			for _, name := range []string{"shell", "read", "codemode", "handoff"} {
				if !strings.Contains(planRequest, `"name":"`+name+`"`) {
					t.Errorf("Plan mode omitted %s", name)
				}
			}
			for _, name := range []string{"exec_command", "write_stdin", "spawn_agent", "subagent_task"} {
				if strings.Contains(planRequest, `"name":"`+name+`"`) {
					t.Errorf("Plan mode exposed %s directly", name)
				}
			}
			if !strings.Contains(planRequest, "Current mode: plan") {
				t.Fatal("planning request omitted the active mode")
			}
			p.await(t, 0, "# Example plan")
			if output := p.output(); strings.Contains(output, "Implement this plan?") || strings.Contains(output, "<proposed_") {
				t.Fatalf("stream exposed a tag or asked for early approval: %q", output)
			}
			p.send(t, "Keep my draft")
			p.await(t, 0, "Keep my draft")
			close(finishFirst)
			p.await(t, 0, "Implement this plan?")
			p.await(t, 0, "1. Yes, implement this plan")
			p.await(t, 0, "2. Yes, clear context and implement")
			p.await(t, 0, "3. No, stay in Plan mode")
			mark := len(p.output())
			p.send(t, "\x1b")
			p.await(t, mark, "Keep my draft")
			p.await(t, mark, "Plan mode (Shift+Tab to cycle)")
			p.send(t, "\x03Refine the approach\r")
			if request := nextRequest(); !strings.Contains(request, "Original planning context") {
				t.Fatal("continuing in Plan mode lost the original context")
			}
			p.await(t, mark, "Implement this plan?")
			items, err := session.List(home, space.Root)
			if err != nil || len(items) != 1 {
				t.Fatalf("planning sessions: %+v, %v", items, err)
			}
			original := items[0].ID

			mark = len(p.output())
			if err := pty.Setsize(p.file, &pty.Winsize{Rows: 20, Cols: 64}); err != nil {
				t.Fatal(err)
			}
			if err := p.cmd.Process.Signal(syscall.SIGWINCH); err != nil {
				t.Fatal(err)
			}
			p.await(t, mark, "# Revised plan")
			p.await(t, mark, "Implement this plan?")
			mark = len(p.output())
			if tc.fresh {
				p.send(t, "\x1b[B\r")
			} else {
				p.send(t, "\r")
			}
			request := nextRequest()
			if !strings.Contains(request, `"name":"write"`) || strings.Count(request, "Please implement the plan.") != 1 ||
				strings.LastIndex(request, "Current mode: execute") <= strings.LastIndex(request, "Current mode: plan") {
				t.Fatal("approval did not start an Agent turn")
			}
			if strings.Contains(request, "Original planning context") == tc.fresh || !strings.Contains(request, "# Revised plan") {
				t.Fatalf("implementation received the wrong context (fresh=%v): %s", tc.fresh, request)
			}
			p.await(t, mark, "Please implement the plan.")
			if request := nextRequest(); !strings.Contains(request, "fixture_plan_completion") {
				t.Fatal("missing plan completion result")
			}
			p.await(t, mark, "Implementation started.")
			p.await(t, strings.LastIndex(p.output(), "Implementation started."), "Plan completed")
			p.await(t, strings.LastIndex(p.output(), "Plan completed"), "Ready")
			if strings.Contains(p.output()[mark:], "Plan mode · Completed") {
				t.Fatal("completion remained in the status line")
			}
			items, err = session.List(home, space.Root)
			count := 1
			if tc.fresh {
				count++
			}
			if err != nil || len(items) != count {
				t.Fatalf("sessions after approval: %+v, %v", items, err)
			}
			var target string
			for _, item := range items {
				source := tc.fresh && item.ID == original
				if item.PendingPlan != nil || item.PlanMode == nil || *item.PlanMode != (source || tc.keepMode) {
					t.Fatalf("unexpected saved state after approval: %+v", item)
				}
				if !source {
					target = item.ID
				}
			}
			mark = len(p.output())
			p.send(t, "Check follow-up mode\r")
			follow := nextRequest()
			if (strings.LastIndex(follow, "Current mode: plan") > strings.LastIndex(follow, "Current mode: execute")) != tc.keepMode {
				t.Fatalf("wrong follow-up mode, expected Plan mode = %t", tc.keepMode)
			}
			p.await(t, mark, "Follow-up received.")
			p.await(t, strings.LastIndex(p.output(), "Follow-up received."), "Ready")
			mark = len(p.output())
			p.send(t, "/new\r")
			p.await(t, mark, "New conversation ·")
			mark = len(p.output())
			p.send(t, "/resume "+target+"\r")
			p.await(t, mark, "Please implement the plan.")
			p.await(t, mark, "Plan completed")
			p.await(t, strings.LastIndex(p.output(), "Plan completed"), "Ready")
			if replay := p.output()[mark:]; strings.Contains(replay, "Implement this plan?") || strings.Contains(replay, "Implement the approved plan") {
				t.Fatalf("replay reopened approval or showed the legacy prompt: %q", replay)
			}
			if tc.fresh {
				resumed := startConfiguredPTY(t, home, "--cwd", cwd, "resume", original)
				resumed.await(t, 0, "# Revised plan")
				resumed.await(t, 0, "Ready")
				if output := resumed.output(); strings.Contains(output, "<proposed_plan>") || strings.Contains(output, "Implement this plan?") {
					t.Fatalf("replay leaked tags or reopened approval: %q", output)
				}
			}
		})
	}
}
