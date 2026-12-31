package relay

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"clara/internal/selected/audit/cloud"
	"clara/internal/testutil"
	"clara/pkg/model"
)

func TestCodeModeAliasAndResponsesFallback(t *testing.T) {
	ctx := t.Context()
	s, _ := catalogCacheFixture(t)
	if err := testutil.Account(ctx, s.DB, "fixture", "fixture@test.local"); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Model string
			Tools []struct{ Type, Name string }
			Input []struct{ Type, Input, Arguments string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Tools) != 1 || len(req.Input) != 3 {
			t.Errorf("request: %+v, %v", req, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch req.Model {
		case "gpt-5.4":
			if req.Tools[0].Type != "custom" || req.Input[1].Type != "custom_tool_call" || req.Input[1].Input != "text(1)" || req.Input[2].Type != "custom_tool_call_output" {
				t.Errorf("native Responses upstream: %+v", req)
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		case "gpt-4.1":
			if req.Tools[0].Type != "function" || req.Input[1].Type != "function_call" || req.Input[1].Arguments != `{"code":"text(1)"}` || req.Input[2].Type != "function_call_output" {
				t.Errorf("fallback Responses upstream: %+v", req)
			}
		default:
			t.Errorf("unknown upstream %s", req.Model)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		const item = `{"type":"function_call","id":"fc_a","call_id":"call_2","name":"codemode","arguments":"{\"code\":\"text(2)\"}"}`
		_, _ = fmt.Fprintf(w, `data: {"type":"response.output_item.added","item":%s,"output_index":0}

data: {"type":"response.output_item.done","item":%s,"output_index":0}

data: {"type":"response.completed","response":{"id":"resp_a","status":"completed","model":"gpt-4.1","output":[%s]}}

`, item, item, item)
	}))
	defer server.Close()
	channel, err := s.PutChannel(ctx, audit.Actor{}, Channel{Name: "codemode", Endpoint: server.URL, Enabled: true, Protocols: []string{"responses"}, Models: []string{"gpt-5.4", "gpt-4.1"}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.PutModel(ctx, audit.Actor{}, Model{ID: "alias", InternalEnabled: true, Automatic: true, Candidates: []Candidate{{ChannelID: channel.ID, Model: "gpt-5.4"}, {ChannelID: channel.ID, Model: "gpt-4.1"}}})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := s.AgentModel(ctx, "fixture", "alias", "")
	if err != nil {
		t.Fatal(err)
	}
	stream, err := agent.Stream(ctx, model.Call{Tools: []model.Tool{model.FunctionTool{Name: "codemode"}}, Prompt: model.Prompt{
		model.NewUserMessage("run"), {Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolName: "codemode", ToolCallID: "call_1", Input: `{"code":"text(1)"}`}}},
		{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: "call_1", Output: model.ToolResultOutputContentText{Text: "1"}}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var got, deltas string
	for part := range stream {
		switch part.Type {
		case model.StreamPartTypeError:
			t.Fatal(part.Error)
		case model.StreamPartTypeToolInputDelta:
			deltas += part.Delta
		case model.StreamPartTypeToolCall:
			got = part.ToolCallInput
		}
	}
	if calls.Load() != 2 || got != `{"code":"text(2)"}` || deltas != got {
		t.Fatalf("fallback called %d, got %q and %q", calls.Load(), got, deltas)
	}
}

func TestCodeModeContinuation(t *testing.T) {
	body := map[string]json.RawMessage{"input": json.RawMessage(`"run"`)}
	prior := makeContinuation(body, continuation{}, [32]byte{}, true, json.RawMessage(`[{"type":"custom_tool_call","id":"ctc_1","name":"codemode","input":"text(1)","call_id":"a"}]`))
	next := map[string]json.RawMessage{"previous_response_id": json.RawMessage(`"prev"`), "input": json.RawMessage(`[{"type":"custom_tool_call_output","call_id":"a","output":"1"}]`)}
	if !prior.replayable || !replay(next, prior) || !strings.Contains(string(next["input"]), `"input":"text(1)"`) || strings.Contains(string(next["input"]), "ctc_1") || next["previous_response_id"] != nil {
		t.Fatalf("continuation: %s", next["input"])
	}
}
