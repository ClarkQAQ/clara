package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"clara/internal/testutil/queuefixture"
)

func TestQueueModelRequests(t *testing.T) {
	queuefixture.Cases(t, func(t *testing.T, ctx context.Context, p *queuefixture.Probe) {
		s := testService(t)
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p.ToolStep(t, r) {
				raw, _ := json.Marshal(map[string]string{"code": queuefixture.Script})
				writeToolStep(w, p.Protocol, 1, "codemode", string(raw))
				return
			}
			if p.Protocol == "responses" {
				writePDFRelayFixture(w, "", nil, "Done.")
			} else {
				writeToolStep(w, p.Protocol, 2, "", "")
			}
		}))
		defer upstream.Close()
		useTestModelRelay(t, s, upstream.URL, p.Protocol)
		id := ordinaryTest(t, s).ID
		submitTest(t, s, id, queuefixture.Start, "steer")
		j := nextJob(t, s, id)
		done := make(chan error, 1)
		go func() { done <- s.run(ctx, j) }()
		p.Queue(t, ctx, func(text string, follow bool) {
			mode := "steer"
			if follow {
				mode = "queue"
			}
			submitTest(t, s, id, text, mode)
		}, func() {
			q := queueTest(t, s, id)
			if len(q.Messages) != 5 {
				t.Fatalf("queued %d items", len(q.Messages))
			}
			if _, err := s.ChangeQueue(ctx, "one", id, q.Messages[4].ID, "withdraw", q.Version); err != nil {
				t.Fatal(err)
			}
		})
		finishedRun(t, done)
		if err := s.promoteQueues(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.run(ctx, nextJob(t, s, id)); err != nil {
			t.Fatal(err)
		}
	})
}
