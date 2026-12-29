package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/accountpreference"
)

func TestConversationAndPersonalAgentRelayRequests(t *testing.T) {
	for _, protocol := range []string{"completions", "responses"} {
		t.Run(protocol, func(t *testing.T) {
			ctx := t.Context()
			s, personal := newSkipReplyCase(t)
			if err := s.Blobs.WriteAccountWithDefaults(ctx, func(*ent.Tx) (string, error) { return "one", nil }); err != nil {
				t.Fatal(err)
			}
			ordinary := ordinaryTest(t, s).ID
			// Old account and conversation settings must not suppress any granted tools.
			if err := s.DB.AccountPreference.Update().Where(accountpreference.AccountIDEQ("one")).
				SetComposer([]byte(`{"toolGroups":{"messages":false,"review":false,"coding":false}}`)).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := s.DB.Conversation.UpdateOneID(ordinary).
				SetMeta(json.RawMessage(`{"toolGroups":{"codemode":false,"subagent":false,"terminal":false}}`)).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			var requests atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				step := requests.Add(1)
				var frame struct {
					Tools []struct {
						Name     string
						Function struct{ Name string }
					}
				}
				if err := json.Unmarshal(body, &frame); err != nil {
					t.Error(err)
				}
				direct := map[string]bool{}
				for _, tool := range frame.Tools {
					direct[tool.Name] = true
					direct[tool.Function.Name] = true
				}
				if !direct["codemode"] || !direct["shell"] || !direct["read"] || direct["message_send"] || direct["inbox_read"] || direct["file_send"] || direct["send_message"] {
					t.Errorf("request %d has unexpected direct tools %v", step, direct)
				}
				// Check the entire request, including account instructions and returned tool descriptions.
				payload := string(body)
				requirePromptText(t, payload, "你好")
				if step <= 3 {
					requirePromptText(t, payload, "# Personal Agent", "tools.message_send", "tools.inbox_read")
					if strings.Contains(payload, "# Conversation Agent") || strings.Contains(payload, "file_send") {
						t.Errorf("request %d mixed conversation tools or instructions into the personal agent", step)
					}
				} else {
					requirePromptText(t, payload, "# Conversation Agent", "# Coding workflow", "Reply directly in assistant text", "send_message only coordinates agent tasks")
					for _, marker := range []string{"# Personal Agent", "message_send", "inbox_read", "channel_list", "skip_reply", "message_react", "face_expression", "manage_conversations"} {
						if strings.Contains(payload, marker) {
							t.Errorf("request %d exposed personal agent content %q in ordinary chat", step, marker)
						}
					}
				}

				switch step {
				case 1, 4:
					const code = `const docs = await api("clara")
return ALL_TOOLS.map(t => (docs.includes(t.name) ? "clara:" : "tool:") + t.name).join(" ") + "\n" + docs`
					writeToolStep(w, protocol, step, "codemode", promptJSON(map[string]string{"code": code}))
					return
				case 2:
					requirePromptText(t, payload, "clara:message_send", "clara:inbox_read", "clara__review__submit")
					writeToolStep(w, protocol, step, "codemode", `{"code":"return await tools.message_send({channel:'web',text:'hello'})"}`)
					return
				case 5:
					requirePromptText(t, payload, "clara:file_send", "clara__subagent__send", "tool:copy", "tool:move")
				}
				if protocol == "responses" {
					writePDFRelayFixture(w, "", nil, "Done.")
				} else {
					writeToolStep(w, protocol, step, "", "")
				}
			}))
			defer upstream.Close()
			useTestModelRelay(t, s, upstream.URL, protocol)
			submitTest(t, s, personal, "你好", "steer")
			if err := s.execute(ctx, nextJob(t, s, personal), s.Clara.stream, s.Clara.checkReply); err != nil {
				t.Fatal(err)
			}
			submitTest(t, s, ordinary, "你好", "steer")
			if err := s.run(ctx, nextJob(t, s, ordinary)); err != nil {
				t.Fatal(err)
			}
			if got := transcript(t, s, personal); !slices.Equal(got, []string{"user:你好", "assistant:hello"}) {
				t.Fatalf("personal reply: %q", got)
			}
			if got := transcript(t, s, ordinary); !slices.Equal(got, []string{"user:你好", "assistant:Done."}) {
				t.Fatalf("ordinary reply: %q", got)
			}
			if requests.Load() != 5 {
				t.Fatalf("got %d requests, want 5", requests.Load())
			}
		})
	}
}
