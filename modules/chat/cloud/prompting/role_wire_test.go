package prompting_test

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
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/models/cloud"
)

func TestConversationAndPersonalAgentRelayRequests(t *testing.T) {
	for _, protocol := range []string{"completions", "responses"} {
		t.Run(protocol, func(t *testing.T) {
			ctx := t.Context()
			s, personal := agenttest.NewSkipReplyCase(t)
			if err := s.Blobs.WriteAccountWithDefaults(ctx, func(*ent.Tx) (string, error) { return "one", nil }); err != nil {
				t.Fatal(err)
			}
			ordinary := agenttest.OrdinaryTest(t, s).ID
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
				if !direct["codemode"] || !direct["shell"] || !direct["read"] || direct["clara__message__send"] || direct["clara__inbox__read"] || direct["file_send"] || direct["send_message"] {
					t.Errorf("request %d has unexpected direct tools %v", step, direct)
				}
				// Check the entire request, including account instructions and returned tool descriptions.
				payload := string(body)
				agenttest.RequirePromptText(t, payload, "你好")
				if strings.Count(payload, "role-all") != 1 || strings.Count(payload, "role-agent") != 1 {
					t.Errorf("request %d did not include both model prompts exactly once", step)
				}
				if step <= 3 {
					agenttest.RequirePromptText(t, payload, "# Personal Agent", "tools.clara__message__send", "tools.clara__inbox__read")
					if strings.Contains(payload, "# Conversation Agent") || strings.Contains(payload, "file_send") {
						t.Errorf("request %d mixed conversation tools or instructions into the personal agent", step)
					}
				} else {
					agenttest.RequirePromptText(t, payload, "# Conversation Agent", "# Coding workflow", "Reply directly in assistant text", "clara__subagent__send coordinates agent tasks")
					for _, marker := range []string{"# Personal Agent", "clara__message__send", "clara__inbox__read", "clara__channel__list", "clara__message__skip_reply", "clara__message__react", "clara__face__set_expression", "manage_conversations"} {
						if strings.Contains(payload, marker) {
							t.Errorf("request %d exposed personal agent content %q in ordinary chat", step, marker)
						}
					}
				}

				switch step {
				case 1, 4:
					const code = `const docs = await api("clara__message","clara__inbox")
return ALL_TOOLS.map(t => (docs.includes(t.name) ? "clara:" : "tool:") + t.name).join(" ") + "\n" + docs`
					agenttest.WriteToolStep(w, protocol, step, "codemode", host.PromptJSON(map[string]string{"code": code}))
					return
				case 2:
					agenttest.RequirePromptText(t, payload, "clara:clara__message__send", "clara:clara__inbox__read", "clara__session__config")
					agenttest.WriteToolStep(w, protocol, step, "codemode", `{"code":"return await tools.clara__message__send({channel:'web',text:'hello'})"}`)
					return
				case 5:
					agenttest.RequirePromptText(t, payload, "clara__subagent__send", "clara__library__copy", "clara__library__move")
				}
				if protocol == "responses" {
					agenttest.WriteRelayFixture(w, "", nil, "Done.")
				} else {
					agenttest.WriteToolStep(w, protocol, step, "", "")
				}
			}))
			defer upstream.Close()
			agenttest.UseTestModelRelayWithModel(t, s, upstream.URL, protocol, relay.Model{AllRequestsPrompt: "role-all", AgentPrompt: "role-agent"})
			agenttest.SubmitTest(t, s, personal, "你好", "steer")
			if err := s.Execution.Execute(ctx, agenttest.NextJob(t, s, personal), s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
				t.Fatal(err)
			}
			agenttest.SubmitTest(t, s, ordinary, "你好", "steer")
			if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, ordinary)); err != nil {
				t.Fatal(err)
			}
			if got := agenttest.Transcript(t, s, personal); !slices.Equal(got, []string{"user:你好", "assistant:hello"}) {
				t.Fatalf("personal reply: %q", got)
			}
			if got := agenttest.Transcript(t, s, ordinary); !slices.Equal(got, []string{"user:你好", "assistant:Done."}) {
				t.Fatalf("ordinary reply: %q", got)
			}
			if requests.Load() != 5 {
				t.Fatalf("got %d requests, want 5", requests.Load())
			}
		})
	}
}
