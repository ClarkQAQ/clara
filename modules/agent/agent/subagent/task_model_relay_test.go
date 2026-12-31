package subagent_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"clara/ent/cloud/event"
	"clara/ent/cloud/requestlog"
	"clara/internal/config"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/audit/cloud"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/composer"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/usage"
	"clara/internal/selected/models/cloud"
	"clara/pkg/core"
	"clara/pkg/tool/subagent"
)

func TestCloudReasoningSelectionThroughRelay(t *testing.T) {
	for _, protocol := range []string{"responses", "completions"} {
		t.Run(protocol, func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			chat := agenttest.OrdinaryTest(t, s)
			var requests atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Reasoning       struct{ Effort string }
					Effort          string `json:"reasoning_effort"`
					Input, Messages json.RawMessage
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				step := requests.Add(1)
				effort, policy := body.Effort, string(body.Messages)
				if protocol == "responses" {
					effort, policy = body.Reasoning.Effort, string(body.Input)
				}
				want := "xhigh"
				if step == 3 || step == 4 {
					want = "low"
				}
				if effort != want {
					t.Errorf("request %d used %q effort, want %q", step, effort, want)
				}
				switch step {
				case 1:
					agenttest.RequirePromptText(t, policy, "Swarm delegation is active")
				case 2:
					agenttest.RequirePromptText(t, policy, "Active workflows: swarm, persistent")
				case 3:
					agenttest.RequirePromptText(t, policy, "Independently verify")
					agenttest.WriteToolStep(w, protocol, step, "codemode", `{"code":"return await tools.clara__verification__report({status:'passed', evidence:'Verified.'})"}`)
					return
				case 4:
					last := strings.LastIndex(policy, "Current mode:")
					if last < 0 || strings.Contains(policy[last:], "Swarm delegation is active") {
						t.Error("switching back to low left Swarm active")
					}
				default:
					t.Errorf("unexpected request %d", step)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				agenttest.WriteToolStep(w, protocol, step, "", "")
			}))
			defer upstream.Close()
			agenttest.UseTestModelRelay(t, s, upstream.URL, protocol, "low", "xhigh", "high")
			for i, mode := range []string{core.Swarm, core.Persistent, ""} {
				_, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{
					Text: fmt.Sprintf("Task %d", i), Selection: &composer.ModelSelection{Alias: "fixture", Effort: "low", RuntimeMode: mode},
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
					t.Fatal(err)
				}
			}
			if requests.Load() != 4 {
				t.Fatalf("got %d requests, want swarm, persistent, verifier and restored low", requests.Load())
			}
		})
	}
}

func TestCloudSubagentModelThroughRelay(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Model    string
			Effort   string `json:"reasoning_effort"`
			Messages json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		step := requests.Add(1)
		target, effort, tokens := "parent-target", "high", 10
		finish := "stop"
		var delta string
		switch step {
		case 1:
			agenttest.RequirePromptText(t, string(input.Messages), "Swarm delegation is active", "Set reasoning per task")
			args := host.PromptJSON(map[string]string{"code": `return await tools.clara__subagent__spawn({name:"sources",role:"researcher",model:"child",reasoning:"low",task:"Check the sources.",wait:true})`})
			finish = "tool_calls"
			delta = fmt.Sprintf(`{"tool_calls":[{"index":0,"id":"call_sources","type":"function","function":{"name":"codemode","arguments":%q}}]}`, args)
		case 2, 3:
			target, effort, tokens = "child-target", "low", 17
			delta = `{"content":"Sources verified."}`
		case 4:
			if !strings.Contains(string(input.Messages), "Sources verified.") {
				t.Error("parent did not receive the child report")
			}
			delta = `{"content":"Done."}`
		default:
			t.Errorf("unexpected model request %d", step)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if input.Model != target || input.Effort != effort {
			t.Errorf("request %d used %q/%q, want %q/%q", step, input.Model, input.Effort, target, effort)
		}
		for _, suffix := range []string{"-all-prompt", "-agent-prompt"} {
			messages := string(input.Messages)
			if strings.Count(messages, suffix) != 1 || !strings.Contains(messages, target+suffix) {
				t.Errorf("request %d did not isolate the %s model prompt", step, target)
			}
		}
		if step == 2 {
			w.Header().Set("Retry-After-Ms", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: "+`{"id":"cmpl_%d","model":%q,"choices":[{"index":0,"delta":%s,"finish_reason":%q}]}`+"\n\n", step, target, delta, finish)
		fmt.Fprintf(w, "data: "+`{"id":"cmpl_%d","model":%q,"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":2,"total_tokens":%d}}`+"\n\ndata: [DONE]\n\n", step, target, tokens-2, tokens)
	}))
	t.Cleanup(upstream.Close)
	gateway, err := relay.New(s.DB, auth.Service{DB: s.DB}, config.Env{}, s.Log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gateway.Close)
	channel, err := gateway.PutChannel(ctx, audit.Actor{}, relay.Channel{
		Name: "fixture", Endpoint: upstream.URL, Enabled: true, Protocols: []string{"completions"}, Models: []string{"parent-target", "child-target"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []relay.Model{
		{ID: "parent", Efforts: []string{"medium", "high"}},
		{ID: "child", Efforts: []string{"low", "medium"}},
	} {
		m.InternalEnabled = true
		m.AllRequestsPrompt, m.AgentPrompt = m.ID+"-target-all-prompt", m.ID+"-target-agent-prompt"
		m.Candidates = []relay.Candidate{{ChannelID: channel.ID, Model: m.ID + "-target"}}
		if _, err := gateway.PutModel(ctx, audit.Actor{}, m); err != nil {
			t.Fatal(err)
		}
	}
	s.ListModels, s.SelectModel, s.ResolveModel = gateway.Models, gateway.SelectModel, gateway.AgentModel
	chat := agenttest.OrdinaryTest(t, s)
	sent, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{
		Text:      "Delegate source verification to child with low effort.",
		Selection: &composer.ModelSelection{Alias: "parent", Effort: "medium", RuntimeMode: core.Swarm},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 4 {
		t.Fatalf("got %d requests, want parent, child, retried child, parent", requests.Load())
	}
	saved := s.DB.Conversation.GetX(ctx, chat.ID)
	if saved.ModelAlias != "parent" || saved.ReasoningEffort != "medium" || saved.RuntimeMode != core.Swarm {
		t.Fatal("delegation changed the conversation's model selection")
	}
	events := s.DB.Event.Query().Where(event.TurnIDEQ(sent.TurnID), event.KindEQ("team")).AllX(ctx)
	if len(events) == 0 {
		t.Fatal("missing child events")
	}
	for _, row := range events {
		var e subagent.Event
		if err := json.Unmarshal([]byte(row.Body), &e); err != nil || e.Model != "child" || e.ReasoningEffort != "low" || e.RuntimeMode != core.Swarm {
			t.Fatalf("child event = %+v, error = %v", e, err)
		}
	}
	agenttest.CountTest(t, 2, s.DB.RequestLog.Query().Where(requestlog.AccountIDEQ("one"), requestlog.AliasEQ("child")))
	agenttest.AssertModelCallLogs(t, s, 1, 2, 1)
	if tokens, err := usage.MonthUsage(ctx, s.DB.Client, "one"); err != nil || tokens != 37 {
		t.Fatalf("account tokens = %d, error = %v", tokens, err)
	}
	if usage, err := usage.ReadLatestContextUsage(ctx, s.DB.Client, chat.ID); err != nil || usage == nil || usage.Calls != 2 || usage.TotalTokens != 20 {
		t.Fatalf("parent context usage = %+v, error = %v", usage, err)
	}
}
