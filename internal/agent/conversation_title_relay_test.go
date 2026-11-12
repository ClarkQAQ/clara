package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-cloud/internal/relay"
	"clara-cloud/internal/requestlog"
)

func TestTemporaryConversationTitleOmitsRelayBodiesAfterSaving(t *testing.T) {
	for _, protocol := range []string{"responses", "completions"} {
		t.Run(protocol, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			const user = "临时对话原文"
			const title = "生成的临时对话标题"
			chat, err := s.CreateTemporaryConversation(ctx, "one", "", "")
			if err != nil {
				t.Fatal(err)
			}
			submitTest(t, s, chat.ID, user, "steer")
			if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if _, err := s.SaveTemporaryConversation(ctx, "one", chat.ID); err != nil {
				t.Fatal(err)
			}

			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var input map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if !strings.Contains(string(input["tool_choice"]), conversationTitleTool) ||
					!strings.Contains(string(input["input"])+string(input["messages"]), user) {
					t.Error("title relay request is missing the selected tool or user input")
				}
				if protocol == "completions" {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: "+`{"id":"cmpl_title","model":"fixture","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_title","type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":null}]}`+"\n\n", conversationTitleTool, `{"title":"`+title+`"}`)
					fmt.Fprint(w, "data: "+`{"id":"cmpl_title","model":"fixture","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":8,"completion_tokens":2,"total_tokens":10}}`+"\n\ndata: [DONE]\n\n")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"id":"resp_title","object":"response","model":"fixture","status":"completed","output":[{"id":"fc_title","call_id":"call_title","type":"function_call","status":"completed","name":%q,"arguments":%q}],"usage":{"input_tokens":8,"output_tokens":2,"total_tokens":10}}`, conversationTitleTool, `{"title":"`+title+`"}`)
			}))
			defer upstream.Close()
			logs := requestlog.New(s.DB)
			if _, err := logs.DB.ExecContext(ctx, "UPDATE request_settings SET record_bodies=1"); err != nil {
				t.Fatal(err)
			}
			gateway, err := relay.New(s.DB, auth.Service{DB: s.DB.For(db.Accounts)}, config.Env{
				Model: "fixture", ModelEndpoint: upstream.URL, ModelProtocol: protocol,
			}, s.Log)
			if err != nil {
				t.Fatal(err)
			}
			s.ResolveModel = gateway.AgentModel
			item, err := s.DB.Q.AgentConversationTitleJob(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.processConversationTitle(ctx, item); err != nil {
				t.Fatal(err)
			}
			saved, err := s.Get(ctx, "one", chat.ID)
			if err != nil || saved.Temporary != 0 || saved.Title != title {
				t.Fatalf("saved conversation title = %q, temporary = %d, error = %v", saved.Title, saved.Temporary, err)
			}
			var sequence int64
			if err := logs.DB.QueryRowContext(ctx, "SELECT sequence FROM request_logs WHERE account_id='one' AND state='succeeded'").Scan(&sequence); err != nil {
				t.Fatal(err)
			}
			for _, direction := range []string{"input", "output"} {
				body, err := logs.Body(ctx, sequence, direction)
				if err != nil || body.State != "unavailable" || len(body.Data) != 0 {
					t.Fatalf("%s body was not omitted: state = %q, size = %d, error = %v", direction, body.State, len(body.Data), err)
				}
			}
			if used, err := monthUsage(ctx, s.DB, "one"); err != nil || used != 10 {
				t.Fatalf("title model usage = %d, error = %v", used, err)
			}
		})
	}
}
