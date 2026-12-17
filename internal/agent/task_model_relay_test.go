package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"clara/internal/audit"
	"clara/internal/auth"
	"clara/internal/config"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/requestlog"
	"clara/internal/relay"
	"clara/pkg/core"
	"clara/pkg/tool"
)

func TestCloudSubagentModelThroughRelay(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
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
			const args = `{"task_name":"sources","role":"researcher","model":"child","reasoning":"low","message":"Check the sources."}`
			finish = "tool_calls"
			delta = fmt.Sprintf(`{"tool_calls":[{"index":0,"id":"call_sources","type":"function","function":{"name":"subagent_task","arguments":%q}}]}`, args)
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
		m.Candidates = []relay.Candidate{{ChannelID: channel.ID, Model: m.ID + "-target"}}
		if _, err := gateway.PutModel(ctx, audit.Actor{}, m); err != nil {
			t.Fatal(err)
		}
	}
	s.ListModels, s.SelectModel, s.ResolveModel = gateway.Models, gateway.SelectModel, gateway.AgentModel
	chat := ordinaryTest(t, s)
	sent, err := s.Submit(ctx, "one", chat.ID, SubmitInput{
		Text:      "Delegate source verification to child with low effort.",
		Selection: &ModelSelection{Alias: "parent", Effort: "medium", RuntimeMode: core.Ultra},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 4 {
		t.Fatalf("got %d requests, want parent, child, retried child, parent", requests.Load())
	}
	saved := s.DB.Conversation.GetX(ctx, chat.ID)
	if saved.ModelAlias != "parent" || saved.ReasoningEffort != "medium" || saved.RuntimeMode != core.Ultra {
		t.Fatal("delegation changed the conversation's model selection")
	}
	events := s.DB.Event.Query().Where(event.TurnIDEQ(sent.TurnID), event.KindEQ("team")).AllX(ctx)
	if len(events) == 0 {
		t.Fatal("missing child events")
	}
	for _, row := range events {
		var e tool.TaskEvent
		if err := json.Unmarshal([]byte(row.Body), &e); err != nil || e.Model != "child" {
			t.Fatalf("child event = %+v, error = %v", e, err)
		}
	}
	countTest(t, 2, s.DB.RequestLog.Query().Where(requestlog.AccountIDEQ("one"), requestlog.AliasEQ("child")))
	assertModelCallLogs(t, s, 1, 2, 1)
	if tokens, err := monthUsage(ctx, s.DB.Client, "one"); err != nil || tokens != 37 {
		t.Fatalf("account tokens = %d, error = %v", tokens, err)
	}
	if usage, err := readLatestContextUsage(ctx, s.DB.Client, chat.ID); err != nil || usage == nil || usage.Calls != 2 || usage.TotalTokens != 20 {
		t.Fatalf("parent context usage = %+v, error = %v", usage, err)
	}
}
