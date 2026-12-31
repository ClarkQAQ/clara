package agent

import (
	"log/slog"
	"testing"

	"clara/internal/agent/conversation"
	"clara/internal/agent/host"
	store "clara/internal/store/cloud"
	"github.com/samber/do/v2"
)

func TestAgentRegistration(t *testing.T) {
	i := do.New(Register)
	if _, err := do.Invoke[*Service](i); err == nil {
		t.Fatal("missing host resources accepted")
	}
	db := new(store.Store)
	do.ProvideValue(i, db)
	do.ProvideValue(i, new(host.Policy))
	do.ProvideValue(i, new(host.Storage))
	do.ProvideValue(i, new(host.Channels))
	do.ProvideValue(i, new(host.AutomationKeys))
	do.ProvideValue(i, new(host.ImageKeys))
	do.ProvideValue(i, new(host.Calendars))
	do.ProvideValue(i, slog.Default())
	a, err := do.Invoke[*Service](i)
	if err != nil {
		t.Fatal(err)
	}
	if a.DB != db || a.Blobs != nil || a.Devices != nil {
		t.Fatal("unexpected storage bindings")
	}
	if a.Conversations != do.MustInvoke[*conversation.Service](i) || a.Conversations != a.Workers.Conversations ||
		a.Execution != a.Workers.Execution || a.Execution.Tools != a.Tools || a.Scheduler != a.Workers.Scheduler {
		t.Fatal("worker and host services differ")
	}
	if a.Scheduler.FinishStoppedTurn == nil || a.Preferences.ClearSuggestions == nil {
		t.Fatal("callbacks missing after construction")
	}
	b := New(db, nil, nil, nil, 3, nil)
	if a.Signals == b.Signals || a.Context == b.Context || a.Scheduler == b.Scheduler || b.Scheduler.Available() != 3 || b.Log != slog.Default() {
		t.Fatal("standalone host did not isolate its state")
	}
}
