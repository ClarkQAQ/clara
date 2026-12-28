package coding

import (
	"context"
	"net/http"
	"testing"

	"clara/internal/testutil/queuefixture"
	"clara/pkg/core/prompt"
)

func TestQueueModelRequests(t *testing.T) {
	queuefixture.Cases(t, func(t *testing.T, ctx context.Context, p *queuefixture.Probe) {
		c, _ := remoteProtocolFixture(t, p.Protocol, nil, func(w http.ResponseWriter, r *http.Request) {
			if p.ToolStep(t, r) {
				sendCodeModeCall(w, p.Protocol, queuefixture.Script, 1)
			} else if p.Protocol == "responses" {
				sendResponseTextSSE(w, "Done.", true)
			} else {
				sendTextSSE(w, "Done.", true)
			}
		})
		run, err := c.Start(ctx, prompt.Execute, queuefixture.Start, false)
		if err != nil {
			t.Fatal(err)
		}
		p.Queue(t, ctx, func(text string, follow bool) {
			if ok, err := c.QueueInput(ctx, run, text, follow); !ok || err != nil {
				t.Fatalf("queued %t: %v", ok, err)
			}
		}, func() {
			q := c.Session.InputQueue()
			if len(q.Pending) != 5 {
				t.Fatalf("queued %d items", len(q.Pending))
			}
			if _, err := c.Session.Withdraw(ctx, q.Pending[4].ID, q.Version); err != nil {
				t.Fatal(err)
			}
		})
		if _, err := run.Wait(ctx); err != nil {
			t.Fatal(err)
		}
	})
}
