//go:build unix

package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clara/internal/selected/coding/code"
	session "clara/internal/selected/coding/code/store"
)

func TestChecklistPTY(t *testing.T) {
	const draft = "Inspect the workspace and verify the changes."
	const reply = "Verification succeeded."
	next, finish := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		body := string(data)
		w.Header().Set("Content-Type", "text/event-stream")
		text := func(content string) {
			fmt.Fprintf(w, "data: "+`{"id":"fixture","choices":[{"index":0,"delta":{"content":%q},"finish_reason":"stop"}]}`+"\n\n", content)
		}
		update := func(id, args string) {
			fmt.Fprintf(w, "data: "+`{"id":"fixture","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":"codemode","arguments":%q}}]},"finish_reason":"tool_calls"}]}`+"\n\n", id, scriptArguments("return await tools.clara__plan__update("+args+")"))
		}
		switch {
		case strings.Contains(body, "fixture_checklist_v2"):
			select {
			case <-finish:
				text(reply)
			case <-r.Context().Done():
				return
			}
		case strings.Contains(body, "fixture_checklist_v1"):
			select {
			case <-next:
				update("fixture_checklist_v2", `{"plan":[{"step":"Inspect files","status":"completed"},{"step":"Verify changes","status":"completed"}],"outcome":"completed","summary":"Checks passed"}`)
			case <-r.Context().Done():
				return
			}
		case strings.Contains(body, "Please implement the plan."):
			update("fixture_checklist_v1", `{"plan":[{"step":"Inspect files","status":"completed"},{"step":"Verify changes","status":"in_progress"}]}`)
		default:
			text(draft)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)
	t.Setenv("CLARA_CODE_ENDPOINT", server.URL+"/v1")
	t.Setenv("CLARA_CODE_PROTOCOL", "completions")
	t.Setenv("CLARA_CODE_MODEL", "fixture")
	t.Setenv("CLARA_CODE_API_KEY", "fixture")
	t.Setenv("NO_COLOR", "1")
	home, cwd := t.TempDir(), t.TempDir()
	p := startConfiguredPTY(t, home, "--cwd", cwd)
	press := func(keys string, expected ...string) {
		t.Helper()
		mark := len(p.output())
		p.send(t, keys)
		for _, label := range expected {
			p.await(t, mark, label)
		}
	}
	p.await(t, 0, "Ready")
	p.await(t, 0, "Plan mode (Shift+Tab to cycle)")
	press("Outline the work\r", draft)
	p.await(t, strings.LastIndex(p.output(), draft), "Ready")
	if strings.Contains(p.output(), "Implement this plan?") {
		t.Fatal("plain reply opened approval before conversion")
	}
	press("/pl\tpro\t\r", "Proposed Plan", "Implement this plan?")
	const activity = "Implementing plan · "
	press("\r", "Please implement the plan.", activity, "✓ Inspect files", "◌ Verify changes")
	if strings.Contains(p.output(), "💡") {
		t.Fatal("unexpected plan icon")
	}
	mark := len(p.output())
	close(next)
	p.await(t, mark, "✓ Verify changes")
	if out := p.output(); strings.Count(out, "◌ Verify changes") != 1 || strings.Count(out, "✓ Verify changes") != 1 || strings.Contains(out, "▸ Checklist") {
		t.Fatal("expected one inline checklist per update")
	}
	if strings.Contains(p.output(), "Plan completed") {
		t.Fatal("completion appeared before the final reply")
	}
	const latest = "Checklist 2/2 · Version 2/2"
	const earlier = "Checklist 1/2 · Version 1/2"
	press("/plan checklist\r", latest)
	press("\x1b[D", earlier, "◌ Verify changes")
	press("\x1b[C", latest, "✓ Verify changes")
	mark = len(p.output())
	press("\x1b", activity)
	close(finish)
	p.await(t, mark, reply)
	const completed = "● Plan completed ("
	p.await(t, strings.LastIndex(p.output(), reply), completed)
	p.await(t, strings.LastIndex(p.output(), completed), "Ready")
	if strings.Contains(p.output()[mark:], "✓ Verify changes") {
		t.Fatal("closing the picker or finishing the run repeated the checklist")
	}

	space, err := coding.ResolveWorkspace(cwd)
	if err != nil {
		t.Fatal(err)
	}
	items, err := session.List(home, space.Root)
	if err != nil || len(items) != 1 {
		t.Fatalf("sessions: %+v, %v", items, err)
	}
	press("/new\r", "New conversation ·")
	mark = len(p.output())
	press("/resume "+items[0].ID+"\r", "Proposed Plan", "◌ Verify changes", "✓ Verify changes", completed, "Ready")
	replay := p.output()[mark:]
	if strings.Contains(replay, activity) || strings.Contains(replay, "Implement this plan?") {
		t.Fatal("resuming a completed plan reopened approval or showed an active plan")
	}
	if strings.Count(replay, "Verify changes") != 2 || strings.Contains(replay, "clara__plan__update") {
		t.Fatal("resuming duplicated the checklist in tool previews")
	}
	press("/plan checklist\r", latest)
	press("\x1b[D", earlier, "◌ Verify changes")
}
