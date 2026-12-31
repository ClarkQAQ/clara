package checkpoint_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/pkg/model"
	"clara/pkg/model/provider"
)

func TestStoppedToolHistorySendsPairedResponsesInput(t *testing.T) {
	s := agenttest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	chat, err := s.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "first input", "steer")
	first := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execution.Receive(ctx, first, state); err != nil {
		t.Fatal(err)
	}
	const (
		known   = "call_saved"
		unknown = "call_interrupted"
		hosted  = "ws_provider"
	)
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: known, ToolName: "read", Input: `{}`},
		model.ToolCallPart{ToolCallID: hosted, ToolName: "web_search", Input: `{}`, ProviderExecuted: true},
		model.ToolResultPart{ToolCallID: hosted, Output: model.ToolResultOutputContentText{Text: "provider result"}, ProviderExecuted: true},
		model.ToolCallPart{ToolCallID: unknown, ToolName: "exec_command", Input: `{}`},
	}}}
	state.Results = map[string]model.Message{known: {Role: model.MessageRoleTool, Content: []model.MessagePart{
		model.ToolResultPart{ToolCallID: known, Output: model.ToolResultOutputContentText{Text: "saved tool result"}},
	}}}
	state.Effects = map[string]bool{unknown: true}
	if err := s.Checkpoint.Save(ctx, first, state); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.Stop(ctx, "one", chat.ID, false, first.Turn); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.ConfirmInterrupted(ctx, "one", chat.ID, first.Turn); err != nil {
		t.Fatal(err)
	}

	type wirePart struct {
		Type   string
		CallID string `json:"call_id"`
		Output string
	}
	requests := make(chan []wirePart, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var call struct{ Input []wirePart }
		if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
			t.Errorf("decode Responses request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- call.Input
		w.Header().Set("Content-Type", "text/event-stream")
		const resource = `{"id":"resp_after_stop","object":"response","model":"fixture","status":"completed","output":[],"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}`
		_, _ = io.WriteString(w, "data: "+`{"type":"response.created","sequence_number":0,"response":`+resource+"}\n\n")
		_, _ = io.WriteString(w, "data: "+`{"type":"response.completed","sequence_number":1,"response":`+resource+"}\n\n")
	}))
	defer upstream.Close()
	client, err := provider.New(provider.WithAPI(provider.APIResponses), provider.WithBaseURL(upstream.URL), provider.WithAPIKey("fixture"))
	if err != nil {
		t.Fatal(err)
	}
	s.Model, err = client.LanguageModel(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "next input", "steer")
	next := agenttest.NextJob(t, s, chat.ID)
	if err := s.Execution.Run(ctx, next); err != nil {
		t.Fatal(err)
	}
	completed, err := s.DB.Run.Get(ctx, next.Turn)
	if err != nil || completed.State != run.StateCompleted {
		t.Fatalf("next turn failed: %+v %v", completed, err)
	}
	var calls, outputs []wirePart
	select {
	case request := <-requests:
		for _, part := range request {
			switch part.Type {
			case "function_call":
				calls = append(calls, part)
			case "function_call_output":
				outputs = append(outputs, part)
			}
		}
	default:
		t.Fatal("next turn did not reach the Responses endpoint")
	}
	wantCalls := []wirePart{{Type: "function_call", CallID: known}, {Type: "function_call", CallID: unknown}}
	wantOutputs := []wirePart{{Type: "function_call_output", CallID: known, Output: "saved tool result"},
		{Type: "function_call_output", CallID: unknown, Output: checkpoint.ToolOutcomeUnknown}}
	if !slices.Equal(calls, wantCalls) || !slices.Equal(outputs, wantOutputs) {
		t.Fatalf("Responses input after stop: calls=%+v outputs=%+v", calls, outputs)
	}
}
