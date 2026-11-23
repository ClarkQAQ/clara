package agent

import (
	"errors"
	"testing"

	"clara-cloud/internal/audit"
	"clara-cloud/internal/runtimesettings"
)

func TestAgentAppliesRuntimeQuotas(t *testing.T) {
	ctx := t.Context()
	service := testService(t)
	initial := runtimesettings.Defaults()
	initial.Agent = runtimesettings.Agent{MaxConcurrentTurns: 3, QuotaConcurrentTurns: 2}
	settings, err := runtimesettings.OpenWithDefaults(ctx, service.DB, initial)
	if err != nil {
		t.Fatal(err)
	}
	service.Settings = settings
	saveLimits := func(limits runtimesettings.Agent) {
		t.Helper()
		if _, err := settings.Update(ctx, audit.Actor{Identity: "one"}, settings.Current().Revision, func(next *runtimesettings.Values) error {
			next.Agent = limits
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := service.DB.UsageMonth.Create().SetAccountID("one").SetMonth(billingMonth()).SetTokens(10).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	first, second := ordinaryTest(t, service), ordinaryTest(t, service)
	submitTest(t, service, first.ID, "already running", "steer")
	current := nextJob(t, service, first.ID)
	firstRun, stopFirst, ok := service.acquire(ctx, current)
	if !ok {
		t.Fatal("failed to acquire the first turn")
	}
	defer stopFirst()

	saveLimits(runtimesettings.Agent{MaxConcurrentTurns: 3, QuotaConcurrentTurns: 1, QuotaTokensPerMonth: 10})
	queued := job{turn: "next", conversation: second.ID, account: "one"}
	if _, stop, ok := service.acquire(ctx, queued); ok {
		stop()
		t.Fatal("accepted a second turn for an account at its new concurrency limit")
	}
	input := SubmitInput{Text: "next message", RequestID: "next-message"}
	if _, err := service.Submit(ctx, "one", second.ID, input); !errors.Is(err, ErrTokenQuota) {
		t.Fatalf("submission at the new token limit: %v", err)
	}
	other := job{turn: "other", conversation: "other-conversation", account: "two"}
	otherRun, stopOther, ok := service.acquire(ctx, other)
	if !ok {
		t.Fatal("account concurrency limit blocked another account")
	}
	defer stopOther()

	saveLimits(runtimesettings.Agent{MaxConcurrentTurns: 1, QuotaConcurrentTurns: 2, QuotaTokensPerMonth: 11})
	if firstRun.Err() != nil || otherRun.Err() != nil {
		t.Fatalf("changing concurrency canceled a running turn: %v, %v", firstRun.Err(), otherRun.Err())
	}
	if _, stop, ok := service.acquire(ctx, queued); ok {
		stop()
		t.Fatal("accepted a new turn above the new deployment concurrency limit")
	}
	if _, err := service.Submit(ctx, "one", second.ID, input); err != nil {
		t.Fatalf("submission below the raised token limit: %v", err)
	}
	queued = nextJob(t, service, second.ID)
	service.release(current, stopFirst)
	service.release(other, stopOther)
	if _, stop, ok := service.acquire(ctx, queued); ok {
		service.release(queued, stop)
	} else {
		t.Fatal("new turn was blocked after the running turns released their slots")
	}
}
