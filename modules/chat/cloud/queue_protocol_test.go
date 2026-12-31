package conversation_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/testutil/queuefixture"
)

func TestQueueModelRequests(t *testing.T) {
	queuefixture.Cases(t, func(t *testing.T, ctx context.Context, p *queuefixture.Probe) {
		s := agenttest.New(t)
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p.ToolStep(t, r) {
				raw, _ := json.Marshal(map[string]string{"code": queuefixture.Script})
				agenttest.WriteToolStep(w, p.Protocol, 1, "codemode", string(raw))
				return
			}
			if p.Protocol == "responses" {
				agenttest.WriteRelayFixture(w, "", nil, "Done.")
			} else {
				agenttest.WriteToolStep(w, p.Protocol, 2, "", "")
			}
		}))
		defer upstream.Close()
		agenttest.UseTestModelRelay(t, s, upstream.URL, p.Protocol)
		id := agenttest.OrdinaryTest(t, s).ID
		agenttest.SubmitTest(t, s, id, queuefixture.Start, "steer")
		j := agenttest.NextJob(t, s, id)
		done := make(chan error, 1)
		go func() { done <- s.Execution.Run(ctx, j) }()
		p.Queue(t, ctx, func(text string, follow bool) {
			mode := "steer"
			if follow {
				mode = "queue"
			}
			agenttest.SubmitTest(t, s, id, text, mode)
		}, func() {
			q := agenttest.QueueTest(t, s, id)
			if len(q.Messages) != 5 {
				t.Fatalf("queued %d items", len(q.Messages))
			}
			if _, err := s.Conversations.ChangeQueue(ctx, "one", id, q.Messages[4].ID, "withdraw", q.Version); err != nil {
				t.Fatal(err)
			}
		})
		agenttest.FinishedRun(t, done)
		if err := s.Conversations.PromoteQueues(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, id)); err != nil {
			t.Fatal(err)
		}
	})
}
