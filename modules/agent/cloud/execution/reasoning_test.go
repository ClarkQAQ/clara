package execution_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/internal/selected/agent/cloud/agenttest"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/models/cloud"
)

func TestReasoningPersistsWithTurn(t *testing.T) {
	for _, variant := range []string{"delta", "item", "completed", "duplicate", "none", "converted", "raw-delta", "raw-done", "raw-item", "raw-completed", "summary-first", "content-first"} {
		t.Run(variant, func(t *testing.T) {
			ctx := t.Context()
			const summary = "\u4e00\u4efd\u6458\u8981"
			const final = "\u6700\u7ec8\u6b63\u6587"
			const rawReasoning = "raw reasoning"
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if r.URL.Path == "/v1/chat/completions" {
					fmt.Fprint(w, `data: {"id":"cmpl","model":"fixture","choices":[{"index":0,"delta":{"reasoning_content":"`+rawReasoning+`","content":"`+final+`"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
					return
				}
				emit := func(kind string, fields map[string]any) {
					fields["type"] = kind
					body, err := json.Marshal(fields)
					if err != nil {
						t.Error(err)
						return
					}
					fmt.Fprintf(w, "data: %s\n\n", body)
				}
				item := map[string]any{"id": "rs_fixture", "type": "reasoning", "status": "completed",
					"summary": []any{map[string]any{"type": "summary_text", "text": summary}}}
				if variant == "delta" || variant == "duplicate" || variant == "summary-first" {
					delta := map[string]any{"sequence_number": 1, "item_id": "rs_fixture", "summary_index": 0, "delta": summary}
					emit("response.reasoning_summary_text.delta", delta)
					emit("response.reasoning_summary_text.delta", delta)
				}
				if strings.HasPrefix(variant, "raw-") || variant == "summary-first" || variant == "content-first" {
					item["content"] = []any{map[string]any{"type": "reasoning_text", "text": rawReasoning}}
					if strings.HasPrefix(variant, "raw-") {
						item["summary"] = []any{}
					}
				}
				if variant == "raw-delta" || variant == "summary-first" || variant == "content-first" {
					emit("response.reasoning_text.delta", map[string]any{"item_id": "rs_fixture", "delta": rawReasoning})
				}
				if variant == "raw-done" {
					emit("response.reasoning_text.done", map[string]any{"item_id": "rs_fixture", "text": rawReasoning})
				}
				if variant == "content-first" {
					emit("response.reasoning_summary_text.delta", map[string]any{"item_id": "rs_fixture", "delta": summary})
				}
				if variant == "item" || variant == "duplicate" || variant == "raw-item" {
					emit("response.output_item.done", map[string]any{"output_index": 0, "item": item})
				}
				emit("response.output_item.added", map[string]any{"output_index": 1, "item": map[string]any{
					"id": "msg_fixture", "type": "message", "role": "assistant", "content": []any{}}})
				emit("response.output_text.delta", map[string]any{"item_id": "msg_fixture", "delta": final})
				message := map[string]any{"id": "msg_fixture", "type": "message", "role": "assistant",
					"content": []any{map[string]any{"type": "output_text", "text": final}}}
				emit("response.output_item.done", map[string]any{"output_index": 1, "item": message})
				output := []any{message}
				if variant == "completed" || variant == "duplicate" || variant == "raw-completed" || variant == "summary-first" || variant == "content-first" {
					output = append([]any{item}, output...)
				}
				emit("response.completed", map[string]any{"response": map[string]any{
					"id": "resp_fixture", "object": "response", "model": "fixture", "status": "completed", "output": output}})
			}))
			defer upstream.Close()

			s := agenttest.New(t)
			protocol := "responses"
			if variant == "converted" {
				protocol = "completions"
			}
			agenttest.UseTestModelRelay(t, s, upstream.URL, protocol)
			chat, err := s.Conversations.Create(ctx, "one", "\u6458\u8981", false)
			if err != nil {
				t.Fatal(err)
			}
			turn, err := s.Conversations.Send(ctx, "one", chat.ID, "\u95ee\u9898", "", "", "user")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Execution.Run(ctx, turnstate.Job{
				Identity: turnstate.Identity{Turn: turn, Account: "one", Conversation: chat.ID, Kind: "ordinary"},
				Cwd:      "local:///",
			}); err != nil {
				t.Fatal(err)
			}
			current, err := s.DB.Run.Get(ctx, turn)
			if err != nil {
				t.Fatal(err)
			}
			text, err := s.DB.Message.Query().Where(message.TurnIDEQ(turn), message.RoleEQ("assistant")).
				Select(message.FieldBody).String(ctx)
			if err != nil || current.State != "completed" || text != final {
				t.Fatalf("unexpected turn result: %s %q %v", current.State, text, err)
			}
			rows, err := s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindIn(
				"model.start", "reasoning.summary", "reasoning.text", "reasoning.preview", "model.end", "text.delta", "step",
			)).Order(event.ByID()).All(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, row := range rows {
				got = append(got, row.Kind+":"+row.Body)
			}
			want := []string{"model.start:"}
			if variant != "none" {
				expected := summary
				if strings.HasPrefix(variant, "raw-") || variant == "converted" || variant == "summary-first" || variant == "content-first" {
					expected = rawReasoning
				}
				want = append(want, "reasoning.text:"+expected)
			}
			want = append(want, "model.end:", "step:final")
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func TestReasoningLivePreview(t *testing.T) {
	for _, variant := range []string{"summary", "content", "converted"} {
		t.Run(variant, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			release := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if variant == "converted" {
					fmt.Fprint(w, "data: {\"id\":\"cmpl\",\"model\":\"fixture\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"\u5b9e\u65f6\u601d\u8003\"}}]}\n\n")
				} else {
					kind := "response.reasoning_summary_text.delta"
					if variant == "content" {
						kind = "response.reasoning_text.delta"
					}
					fmt.Fprintf(w, "data: {\"type\":%q,\"item_id\":\"rs_fixture\",\"delta\":\"\u5b9e\u65f6\u601d\u8003\"}\n\n", kind)
				}
				w.(http.Flusher).Flush()
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				if variant == "converted" {
					fmt.Fprint(w, "data: {\"id\":\"cmpl\",\"model\":\"fixture\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"\u56de\u7b54\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
				} else {
					fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_fixture\",\"delta\":\"\u56de\u7b54\"}\n\n")
					fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_fixture\",\"status\":\"completed\",\"output\":[{\"id\":\"msg_fixture\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"\u56de\u7b54\"}]}]}}\n\n")
				}
			}))
			defer upstream.Close()
			defer cancel()
			s := agenttest.New(t)
			protocol := "responses"
			if variant == "converted" {
				protocol = "completions"
			}
			agenttest.UseTestModelRelay(t, s, upstream.URL, protocol)
			chat, err := s.Conversations.Create(ctx, "one", "\u601d\u8003", false)
			if err != nil {
				t.Fatal(err)
			}
			turn, err := s.Conversations.Send(ctx, "one", chat.ID, "\u95ee\u9898", "", "", "user")
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			finished := make(chan struct{})
			defer func() {
				cancel()
				<-finished
			}()
			go func() {
				defer close(finished)
				done <- s.Execution.Run(ctx, turnstate.Job{
					Identity: turnstate.Identity{Turn: turn, Account: "one", Conversation: chat.ID, Kind: "ordinary"},
					Cwd:      "local:///",
				})
			}()
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				body, err := s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ("reasoning.preview")).
					Select(event.FieldBody).String(ctx)
				if err == nil {
					var preview relay.ReasoningPreview
					if err := json.Unmarshal([]byte(body), &preview); err != nil {
						t.Fatal(err)
					}
					if preview.Text != "\u5b9e\u65f6\u601d\u8003" || !preview.Active {
						t.Fatalf("preview: %+v", preview)
					}
					break
				}
				if !ent.IsNotFound(err) {
					t.Fatal(err)
				}
				select {
				case err := <-done:
					t.Fatalf("finished before preview: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-ticker.C:
				}
			}
			close(release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			text, err := s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ("reasoning.text")).
				Select(event.FieldBody).String(ctx)
			if err != nil || text != "\u5b9e\u65f6\u601d\u8003" {
				t.Fatalf("persisted: %q, %v", text, err)
			}
			agenttest.CountTest(t, 0, s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ("reasoning.preview")))
		})
	}
}

func TestReasoningBatchesAfterLegacySummary(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat, err := s.Conversations.Create(ctx, "one", "\u601d\u8003", false)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.Conversations.Send(ctx, "one", chat.ID, "\u95ee\u9898", "", "", "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Events.Emit(ctx, chat.ID, turn, "reasoning.summary", strings.Repeat("x", (16<<10)-5)); err != nil {
		t.Fatal(err)
	}
	want := strings.Repeat("文", 16<<10) + "end"
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		return s.Execution.SaveReasoningText(ctx, tx, turnstate.Job{Identity: turnstate.Identity{Turn: turn, Conversation: chat.ID}}, want)
	})
	if err != nil {
		t.Fatal(err)
	}
	parts, err := s.DB.Event.Query().Where(event.TurnIDEQ(turn), event.KindEQ("reasoning.text")).
		Order(event.ByID()).Select(event.FieldBody).Strings(ctx)
	if err != nil || len(parts) < 2 || strings.Join(parts, "") != want {
		t.Fatalf("reasoning batches: %d, %v", len(parts), err)
	}
}
