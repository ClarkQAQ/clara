package channel

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/channel/wire"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-cloud/internal/testutil"
)

type deliveryAdapter struct {
	calls   []string
	failure error
}

func (a *deliveryAdapter) Send(_ context.Context, _ string, text string) error {
	a.calls = append(a.calls, text)
	return a.failure
}
func (a *deliveryAdapter) Receive(context.Context, string, wire.Receiver) (string, error) {
	return "", nil
}
func (a *deliveryAdapter) Close() error { return nil }

func TestMessageDeliveryOrderingRetryAndRouteInvalidation(t *testing.T) {
	ctx := context.Background()
	cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20, SecretsConfigKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}
	database, err := db.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	for _, account := range []string{"one", "two"} {
		if err := testutil.Account(ctx, database, account, account+"@test.local"); err != nil {
			t.Fatal(err)
		}
	}
	blobs, err := blob.New(ctx, database, cfg)
	if err != nil {
		t.Fatal(err)
	}
	agents := agent.New(database, blobs, nil, agent.Demo{}, 2, slog.Default())
	service, err := New(database, blobs, agents.Clara, cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	binding, err := service.Put(ctx, "one", "", "telegram", "123", "123:"+strings.Repeat("a", 25), true)
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := service.enabled(ctx)
	if err != nil {
		t.Fatal(err)
	}
	binding = bindings[binding.ID]
	c, err := agents.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	run, err := agents.Send(ctx, "one", c.ID, "input", "", "input", "user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agents.DB.ExecContext(ctx, "UPDATE resident_runs SET state='running' WHERE id=?", run); err != nil {
		t.Fatal(err)
	}
	send := func(call, text string) agent.SentMessage {
		t.Helper()
		sent, err := agents.Clara.SendOutput(ctx, "one", c.ID, run, call, agent.SendOutput{Channel: binding.ID, Text: text})
		if err != nil {
			t.Fatal(err)
		}
		return sent
	}
	first := send("first", "one")
	second := send("second", "two")
	adapter := &deliveryAdapter{failure: errors.New("acknowledgment lost")}
	if err := service.deliver(ctx, binding, adapter); err == nil {
		t.Fatal("unknown result not returned")
	}
	if err := service.deliver(ctx, binding, adapter); err != nil {
		t.Fatal(err)
	}
	if len(adapter.calls) != 1 {
		t.Fatal("later send overtook unknown first send")
	}
	var status string
	if err := agents.DB.QueryRowContext(ctx, "SELECT delivery_state FROM messages WHERE id=?", first.ID).Scan(&status); err != nil || status != "interrupted" {
		t.Fatalf("%s %v", status, err)
	}
	if err := service.Retry(ctx, "one", c.ID, run, second.ID); err == nil {
		t.Fatal("retried a message that was not interrupted")
	}
	if err := service.Retry(ctx, "two", c.ID, run, first.ID); err == nil {
		t.Fatal("retried another account's message")
	}
	if err := service.Retry(ctx, "one", c.ID, run, first.ID); err != nil {
		t.Fatal(err)
	}
	adapter.failure = nil
	for range 2 {
		if err := service.deliver(ctx, binding, adapter); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(adapter.calls, ",") != "one,one,two" {
		t.Fatalf("order %v", adapter.calls)
	}
	third := send("third", "old target")
	if err := service.Delete(ctx, "two", binding.ID); err != nil {
		t.Fatal(err)
	}
	if err := agents.DB.QueryRowContext(ctx, "SELECT delivery_state FROM messages WHERE id=?", third.ID).Scan(&status); err != nil || status != "pending" {
		t.Fatalf("another account's delete changed pending delivery: %s %v", status, err)
	}
	if _, err := service.Put(ctx, "one", binding.ID, "telegram", "456", "456:"+strings.Repeat("b", 25), true); err != nil {
		t.Fatal(err)
	}
	if err := service.deliver(ctx, binding, adapter); err != nil {
		t.Fatal(err)
	}
	if len(adapter.calls) != 3 {
		t.Fatal("stale binding delivered after route changed")
	}
	if err := agents.DB.QueryRowContext(ctx, "SELECT delivery_state FROM messages WHERE id=?", third.ID).Scan(&status); err != nil || status != "canceled" {
		t.Fatalf("old route %s %v", status, err)
	}
	if err := service.Retry(ctx, "one", c.ID, run, third.ID); err == nil {
		t.Fatal("canceled delivery retargeted")
	}
}
