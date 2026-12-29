package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	logrow "clara/ent/cloud/requestlog"
	"clara/internal/audit"
	"clara/internal/auth"
	"clara/internal/config"
	"clara/internal/relay"
	"clara/internal/requestlog"
)

func useTestModelRelay(t *testing.T, s *Service, endpoint, protocol string, efforts ...string) {
	t.Helper()
	useTestModelRelayWithModel(t, s, endpoint, protocol, relay.Model{Efforts: efforts})
}

func useTestModelRelayWithModel(t *testing.T, s *Service, endpoint, protocol string, model relay.Model) {
	t.Helper()
	useTestModelRelayChannel(t, s, endpoint, protocol, model, nil)
}

func useTestModelRelayChannel(t *testing.T, s *Service, endpoint, protocol string, model relay.Model, parameters *string) {
	t.Helper()
	ctx := t.Context()
	cfg := config.Env{SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32))}
	gateway, err := relay.New(s.DB, auth.Service{DB: s.DB}, cfg, s.Log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gateway.Close)
	channel, err := gateway.PutChannel(ctx, audit.Actor{}, relay.Channel{
		Name: "fixture", Endpoint: endpoint, Enabled: true, Protocols: []string{protocol}, Models: []string{"fixture"}, Parameters: parameters,
	})
	if err != nil {
		t.Fatal(err)
	}
	model.ID = "fixture"
	model.InternalEnabled = true
	model.Candidates = []relay.Candidate{{ChannelID: channel.ID, Model: "fixture"}}
	if _, err := gateway.PutModel(ctx, audit.Actor{}, model); err != nil {
		t.Fatal(err)
	}
	s.ResolveModel = gateway.AgentModel
}

func TestTemporaryConversationTitleOmitsRelayBodiesAfterSaving(t *testing.T) {
	for _, protocol := range []string{"responses", "completions"} {
		t.Run(protocol, func(t *testing.T) {
			ctx := t.Context()
			s := testService(t)
			const user = "\u4e34\u65f6\u5bf9\u8bdd\u539f\u6587"
			const title = "\u751f\u6210\u7684\u4e34\u65f6\u5bf9\u8bdd\u6807\u9898"
			chat, err := s.CreateTemporaryConversation(ctx, "one", "", "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Submit(ctx, "one", chat.ID, SubmitInput{
				Text: user, Mode: "steer", Selection: &ModelSelection{Alias: "fixture", Effort: "high"},
			}); err != nil {
				t.Fatal(err)
			}
			if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if _, err := s.SaveTemporaryConversation(ctx, "one", chat.ID); err != nil {
				t.Fatal(err)
			}

			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var input struct {
					ToolChoice      json.RawMessage `json:"tool_choice"`
					Input           json.RawMessage
					Messages        json.RawMessage
					ReasoningEffort string `json:"reasoning_effort"`
					Reasoning       struct{ Effort string }
					Tools           []struct {
						Type, Name string
						Function   struct{ Name string }
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if string(input.ToolChoice) != `"auto"` {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, `{"error":{"message":"Thinking mode does not support this tool_choice","type":"invalid_request_error","code":"invalid_request_error"}}`)
					return
				}
				if len(input.Tools) != 1 || input.Tools[0].Type != "function" ||
					!strings.Contains(string(input.Input)+string(input.Messages), user) {
					t.Error("title relay request is missing the function tool or user input")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				name, effort := input.Tools[0].Name, input.Reasoning.Effort
				if protocol == "completions" {
					name, effort = input.Tools[0].Function.Name, input.ReasoningEffort
				}
				if name != conversationTitleTool || effort != "high" {
					t.Errorf("title relay request tool = %q, effort = %q", name, effort)
					w.WriteHeader(http.StatusBadRequest)
					return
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
			if err := s.DB.RequestSetting.UpdateOneID(1).SetRecordBodies(true).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			useTestModelRelay(t, s, upstream.URL, protocol, "high")
			item, err := s.nextConversationTitleJob(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.processConversationTitle(ctx, item, conversationTitleTimeout); err != nil {
				t.Fatal(err)
			}
			saved, err := s.Get(ctx, "one", chat.ID)
			if err != nil || saved.Temporary || saved.Title != title {
				t.Fatalf("saved conversation title = %q, temporary = %v, error = %v", saved.Title, saved.Temporary, err)
			}
			var sequence int64
			var state string
			titleTestWait(t, func(ctx context.Context) (string, error) {
				row, err := s.DB.RequestLog.Query().Where(logrow.AccountIDEQ("one")).Only(ctx)
				if err != nil {
					return "", err
				}
				sequence, state = row.ID, string(row.State)
				if state == "running" {
					return "running", nil
				}
				return "finished", nil
			}, "finished")
			if state != "succeeded" {
				t.Fatalf("title relay log state = %q", state)
			}
			for _, direction := range []string{"input", "output"} {
				body, err := logs.Body(ctx, sequence, direction)
				if err != nil || body.State != requestlog.StateOmitted || len(body.Data) != 0 {
					t.Fatalf("%s body was not omitted: state = %q, size = %d, error = %v", direction, body.State, len(body.Data), err)
				}
			}
			if used, err := monthUsage(ctx, s.DB.Client, "one"); err != nil || used != 10 {
				t.Fatalf("title model usage = %d, error = %v", used, err)
			}
		})
	}
}
