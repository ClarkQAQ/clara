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

	"clara/pkg/tool/question"
)

func TestQuotedQuestionGroupPTY(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, "data: "+`{"id":"question","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"ask","type":"function","function":{"name":"codemode","arguments":"{\"code\":\"return await tools.clara__question__ask({\\\"questions\\\":[{\\\"id\\\":\\\"a\\\",\\\"question\\\":\\\"Pick a color\\\",\\\"options\\\":[\\\"Blue\\\",\\\"Green\\\"]},{\\\"id\\\":\\\"b\\\",\\\"text\\\":\\\"Pick a shape\\\"},{\\\"id\\\":\\\"c\\\",\\\"text\\\":\\\"Why?\\\"}]})\"}"}}]},"finish_reason":null}]}`+"\n\n")
			fmt.Fprint(w, "data: "+`{"id":"question","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
		default:
			var request struct {
				Messages []struct {
					Role    string
					Content json.RawMessage
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				return
			}
			var replies question.Replies
			for _, m := range request.Messages {
				if m.Role != "user" {
					continue
				}
				var text string
				if json.Unmarshal(m.Content, &text) == nil {
					replies = append(replies, question.ParseReplies(text)...)
				}
			}
			if len(replies) != 2 || replies[0].Question != "Pick a color" || replies[0].Answer != "Green" || replies[1].Question != "Why?" || replies[1].Answer != "Custom reason" || !strings.HasSuffix(replies[1].QuestionItemID, ",2]") {
				t.Errorf("unexpected question reply %+v", replies)
			}
			fmt.Fprint(w, "data: "+`{"id":"final","choices":[{"index":0,"delta":{"content":"Group received."},"finish_reason":null}]}`+"\n\n")
			fmt.Fprint(w, "data: "+`{"id":"final","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)
	t.Setenv("CLARA_CODE_ENDPOINT", server.URL+"/v1")
	t.Setenv("CLARA_CODE_PROTOCOL", "completions")
	t.Setenv("CLARA_CODE_MODEL", "fixture")
	t.Setenv("CLARA_CODE_API_KEY", "fixture")
	p := startConfiguredPTY(t, t.TempDir(), "--cwd", t.TempDir(), "-c", "tui.prompt_suggestions=false")
	p.await(t, 0, "Ready")
	send := func(keys, expect string) {
		t.Helper()
		mark := len(p.output())
		p.send(t, keys)
		p.await(t, mark, expect)
	}
	send("Ask me a group.\r", "Question 1/3")
	send("2", "Question 2/3")
	send("\x13", "Question 3/3")
	send("Custom reason", "Custom reason")
	send("\x1b", "Plan mode")
	send("/run answer\r", "Custom reason")
	if got := calls.Load(); got != 1 {
		t.Fatalf("extra model calls before submission %d", got)
	}
	send("\r", "Group received.")
	if strings.Contains(p.output(), "send_user_message_question_reply") || calls.Load() != 2 {
		t.Fatal("exposed internal tags or sent duplicate answers")
	}
}
