package agent

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/audit"
	"clara/internal/config"
	"clara/internal/db/ent"
	"clara/internal/db/ent/agenttickrun"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/residentagent"
	"clara/internal/db/entstore"
	"clara/internal/runtimesettings"
	"clara/internal/testutil/postgresfixture"
	"clara/pkg/model"
)

func testAgentTickOwner(t *testing.T) (*Service, *ent.Conversation, int64) {
	t.Helper()
	s := testService(t)
	ctx := t.Context()
	chat, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	at := now()
	if err := s.initializeAgentTickSchedules(ctx, at); err != nil {
		t.Fatal(err)
	}
	return s, chat, at
}

func setTickSettings(t *testing.T, s *Service, enabled bool, interval time.Duration) {
	t.Helper()
	ctx := t.Context()
	if s.Settings == nil {
		settings, err := runtimesettings.Open(ctx, s.DB)
		if err != nil {
			t.Fatal(err)
		}
		s.Settings = settings
	}
	_, err := s.Settings.Update(ctx, audit.Actor{Identity: "one"}, s.Settings.Current().Revision, func(next *runtimesettings.Values) error {
		next.Agent.TickEnabled = enabled
		next.Agent.TickInterval = interval
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s.NotifyLimitsChanged()
}

func requireTickClaim(t *testing.T, s *Service, key string, at int64) *tickClaim {
	t.Helper()
	claim, err := s.claimAgentTick(t.Context(), "one", key, at)
	if err != nil || claim == nil {
		t.Fatalf("claim %s: %v", key, err)
	}
	return claim
}

func requireTickStatus(t *testing.T, s *Service, nextAt int64, state, reason string) TickStatus {
	t.Helper()
	status, err := s.ListAgentTicks(t.Context(), "one", 0)
	if err != nil || status.NextAt != nextAt || len(status.Runs) == 0 ||
		status.Runs[0].State != state || status.Runs[0].Reason != reason {
		t.Fatalf("unexpected Tick state: %+v, %v", status, err)
	}
	return status
}

func TestAgentTickConditionalCommit(t *testing.T) {
	s, chat, at := testAgentTickOwner(t)
	ctx := t.Context()
	initial, err := workingContext(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	status, err := s.ListAgentTicks(ctx, "one", 0)
	if err != nil || status.Interval != 2*time.Hour || status.NextAt != at+status.Interval.Milliseconds() || len(status.Runs) != 0 {
		t.Fatalf("initial Tick schedule: %+v, %v", status, err)
	}
	if claim, err := s.claimAgentTick(ctx, "one", "too-early", status.NextAt-1); err != nil || claim != nil {
		t.Fatalf("unexpected early Tick claim: %v, %v", claim, err)
	}

	first := requireTickClaim(t, s, "tick-1", status.NextAt)
	finish := status.NextAt + 250
	quiet := tickResidentResult{tickOrganizationReport: tickOrganizationReport{
		Summary: "Nothing useful to retain.", NextAfter: 5 * time.Minute,
	}}
	if err := s.finishAgentTick(ctx, first, quiet, nil, finish); err != nil {
		t.Fatal(err)
	}
	status = requireTickStatus(t, s, finish+quiet.NextAfter.Milliseconds(), "discarded", "no_update")
	if status.Runs[0].OrganizationSummary != quiet.Summary || status.Runs[0].WebReason != "" {
		t.Fatalf("quiet Tick missed its summary: %+v", status)
	}

	second := requireTickClaim(t, s, "tick-2", status.NextAt)
	if second.input.BaselineAt != finish {
		t.Fatalf("next Tick references %d instead of the previous completion at %d", second.input.BaselineAt, finish)
	}
	finish = status.NextAt + 250
	retained := tickResidentResult{
		Acted: true,
		tickOrganizationReport: tickOrganizationReport{
			Summary: "Updated an account preference.", NextAfter: 2 * status.Interval,
		},
	}
	for range 2 {
		if err := s.finishAgentTick(ctx, second, retained, nil, finish); err != nil {
			t.Fatal(err)
		}
	}
	status = requireTickStatus(t, s, finish+status.Interval.Milliseconds(), "committed", "organization_completed")
	if status.Runs[0].OrganizationSummary != retained.Summary || len(status.Runs) != 2 {
		t.Fatalf("Tick did not commit once: %+v", status)
	}

	third := requireTickClaim(t, s, "tick-3", status.NextAt)
	stateEvents := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ("state"), event.TurnIDEQ(""))
	started, err := stateEvents.Clone().Order(ent.Desc(event.FieldID)).FirstID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	finish = status.NextAt + 500
	staged := tickResidentResult{
		tickOrganizationReport: tickOrganizationReport{Summary: "Uncommitted summary.", NextAfter: time.Minute},
	}
	if err := s.finishAgentTick(ctx, third, staged, context.DeadlineExceeded, finish); err != nil {
		t.Fatal(err)
	}
	countTest(t, 1, stateEvents.Where(event.IDGT(started)))
	status = requireTickStatus(t, s, finish+status.Interval.Milliseconds(), "failed", "timeout")
	if status.Runs[0].OrganizationSummary != "" {
		t.Fatalf("failed Tick published a summary: %+v", status)
	}

	fourth := requireTickClaim(t, s, "tick-4", status.NextAt)
	finish = status.NextAt + 500
	if err := s.finishAgentTick(ctx, fourth, tickResidentResult{}, nil, finish); err != nil {
		t.Fatal(err)
	}
	status = requireTickStatus(t, s, finish+status.Interval.Milliseconds(), "discarded", "no_update")
	if status.Runs[0].OrganizationState != "unchanged" || status.Runs[0].OrganizationSummary != "" {
		t.Fatalf("empty Tick reported a change: %+v", status)
	}

	final, err := workingContext(ctx, s.DB.Client, chat.ID)
	if err != nil || final.Version != initial.Version || !bytes.Equal(final.History, initial.History) ||
		!bytes.Equal(final.PromptWindow, initial.PromptWindow) {
		t.Fatalf("Tick changed interactive context: %+v, %v", final, err)
	}
	other, err := s.ListAgentTicks(ctx, "two", 0)
	if err != nil || len(other.Runs) != 0 {
		t.Fatalf("other account sees Tick runs: %+v, %v", other, err)
	}
}

func TestAgentTickFollowsSettleAgainstClaimedRevisions(t *testing.T) {
	s, _, _ := testAgentTickOwner(t)
	ctx := t.Context()
	add := func(account, target string) TickSubscription {
		t.Helper()
		follow, err := s.PutTickSubscription(ctx, account, TickSubscription{Target: target})
		if err != nil {
			t.Fatal(err)
		}
		return follow
	}
	checked := add("one", "clara releases")
	skipped := add("one", "go releases")
	edited := add("one", "https://Example.com#release")
	removed := add("one", "old topic")
	foreign := add("two", "foreign topic")
	if duplicate := add("one", " https://example.com/ "); duplicate.ID != edited.ID {
		t.Fatalf("equivalent URL created another follow: %+v", duplicate)
	}

	at := now() + 1000
	first := requireTickClaim(t, s, "follow-1", at)
	if len(first.input.PendingFollows) != 4 {
		t.Fatalf("initial pending follows: %+v", first.input.PendingFollows)
	}
	if _, err := s.PutTickSubscription(ctx, "one", TickSubscription{ID: edited.ID, Target: "different topic"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTickSubscription(ctx, "one", removed.ID); err != nil {
		t.Fatal(err)
	}
	added := add("one", "added during Tick")
	result := tickResidentResult{tickOrganizationReport: tickOrganizationReport{
		CheckedFollowIDs: []string{checked.ID, checked.ID, edited.ID, removed.ID, added.ID, foreign.ID},
	}}
	if err := s.finishAgentTick(ctx, first, result, nil, at+1); err != nil {
		t.Fatal(err)
	}
	status := requireTickStatus(t, s, at+1, "discarded", "no_update")
	if status.Runs[0].Trigger != "subscription" || status.Runs[0].Checked != 1 {
		t.Fatalf("unexpected check count: %+v", status.Runs[0])
	}
	follows, err := s.ListTickSubscriptions(ctx, "one")
	if err != nil || len(follows) != 4 {
		t.Fatalf("list follows: %+v, %v", follows, err)
	}
	for _, follow := range follows {
		var want int64
		if follow.ID == checked.ID {
			want = at + 1
		}
		if follow.LastCheckedAt != want {
			t.Errorf("check time for %s = %d, want %d", follow.Target, follow.LastCheckedAt, want)
		}
	}
	others, err := s.ListTickSubscriptions(ctx, "two")
	if err != nil || len(others) != 1 || others[0].LastCheckedAt != 0 {
		t.Fatalf("Tick updated another account's follow: %+v, %v", others, err)
	}

	second := requireTickClaim(t, s, "follow-2", status.NextAt)
	var ids []string
	for _, follow := range second.input.PendingFollows {
		ids = append(ids, follow.ID)
	}
	if len(ids) != 2 || !slices.Contains(ids, edited.ID) || !slices.Contains(ids, added.ID) {
		t.Fatalf("new revisions were not rescheduled: %+v", second.input.PendingFollows)
	}
	result.CheckedFollowIDs = ids
	if err := s.finishAgentTick(ctx, second, result, context.Canceled, at+2); err != nil {
		t.Fatal(err)
	}
	status = requireTickStatus(t, s, at+2, "interrupted", "execution_interrupted")
	retry := requireTickClaim(t, s, "follow-retry", status.NextAt)
	if len(retry.input.PendingFollows) != len(ids) {
		t.Fatalf("interrupted Tick consumed pending follows: %+v", retry.input.PendingFollows)
	}
	if err := s.finishAgentTick(ctx, retry, result, context.DeadlineExceeded, at+3); err != nil {
		t.Fatal(err)
	}
	status = requireTickStatus(t, s, at+3+status.Interval.Milliseconds(), "failed", "timeout")
	if status.Runs[0].Checked != 0 {
		t.Fatalf("failed Tick recorded checks: %+v", status.Runs[0])
	}

	third := requireTickClaim(t, s, "follow-3", status.NextAt)
	if len(third.input.PendingFollows) != 0 {
		t.Fatalf("completed triggers remained pending: %+v", third.input.PendingFollows)
	}
	result.CheckedFollowIDs = []string{skipped.ID}
	if err := s.finishAgentTick(ctx, third, result, nil, status.NextAt+1); err != nil {
		t.Fatal(err)
	}
	follows, err = s.ListTickSubscriptions(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	for _, follow := range follows {
		if follow.ID == skipped.ID && follow.LastCheckedAt != status.NextAt+1 {
			t.Fatalf("periodic Tick did not update the older follow: %+v", follow)
		}
		if slices.Contains(ids, follow.ID) && follow.LastCheckedAt != 0 {
			t.Fatalf("failed Tick changed a check time: %+v", follow)
		}
	}
}

func TestAgentTickRecoveryAndHistory(t *testing.T) {
	s, chat, at := testAgentTickOwner(t)
	ctx := t.Context()
	previous := s.Limits().TickInterval
	const interval = 10 * time.Minute
	setTickSettings(t, s, true, interval)
	if applied, err := s.syncAgentTickSchedules(ctx, previous); err != nil || applied != interval {
		t.Fatalf("updated interval = %s, %v", applied, err)
	}
	status, err := s.ListAgentTicks(ctx, "one", 0)
	if err != nil || status.Interval != interval || status.NextAt != at+interval.Milliseconds() {
		t.Fatalf("shortened default interval not applied: %+v, %v", status, err)
	}
	at = status.NextAt
	var group sync.WaitGroup
	var claimed atomic.Int32
	for i := range 8 {
		group.Go(func() {
			claim, err := s.claimAgentTick(ctx, "one", fmt.Sprintf("contender-%d", i), at)
			if err != nil {
				t.Error(err)
			}
			if claim != nil {
				claimed.Add(1)
			}
		})
	}
	group.Wait()
	status = requireTickStatus(t, s, 0, "running", "")
	if claimed.Load() != 1 || !status.Running {
		t.Fatalf("concurrent Tick claim count %d, status %+v", claimed.Load(), status)
	}
	stateEvents := s.DB.Event.Query().Where(event.ConversationIDEQ(chat.ID), event.KindEQ("state"), event.TurnIDEQ(""))
	countTest(t, 1, stateEvents.Clone())
	if err := s.recoverAgentTicks(ctx, at+100); err != nil {
		t.Fatal(err)
	}
	countTest(t, 2, stateEvents)
	status = requireTickStatus(t, s, at+100+interval.Milliseconds(), "interrupted", "server_restarted")
	if status.Running {
		t.Fatalf("recovered Tick still running: %+v", status)
	}
	agentID, err := s.DB.ResidentAgent.Query().Where(residentagent.AccountIDEQ("one")).OnlyID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := range TickRunPageSize + 1 {
		if err := s.DB.AgentTickRun.Create().SetKey(fmt.Sprintf("past-run-%d", i)).SetAgentID(agentID).
			SetScheduledAt(at).SetStartedAt(at).SetFinishedAt(at).SetState(agenttickrun.StateDiscarded).
			SetTrigger(agenttickrun.TriggerScheduled).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	page, err := s.ListAgentTicks(ctx, "one", 0)
	if err != nil || page.NextBefore <= 0 || len(page.Runs) != TickRunPageSize {
		t.Fatalf("first Tick history page: %+v, %v", page, err)
	}
	older, err := s.ListAgentTicks(ctx, "one", page.NextBefore)
	if err != nil || older.NextBefore != 0 || len(older.Runs) != 2 || older.Runs[1].State != "interrupted" {
		t.Fatalf("second Tick history page: %+v, %v", older, err)
	}
	attention, err := s.ListFilteredAgentTicks(ctx, "one", 0, "needs_attention", false)
	if err != nil || len(attention.Runs) != 1 || attention.Runs[0].State != "interrupted" || attention.NextBefore != 0 {
		t.Fatalf("filtered history missed older interruption: %+v, %v", attention, err)
	}
	hidden, err := s.ListFilteredAgentTicks(ctx, "one", 0, "completed", true)
	if err != nil || len(hidden.Runs) != 0 || hidden.NextBefore != 0 {
		t.Fatalf("scheduled heartbeats were not hidden: %+v, %v", hidden, err)
	}

}

func testAgentTickDatabases(t *testing.T, check func(*testing.T, *Service)) {
	t.Helper()
	t.Run("SQLite", func(t *testing.T) { check(t, testService(t)) })
	t.Run("PostgreSQL", func(t *testing.T) {
		cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
		database, err := entstore.Initialize(t.Context(), entstore.Config{DataRoot: cfg.DataRoot, DatabaseURL: postgresfixture.DSN(t)})
		if err != nil {
			t.Fatal(err)
		}
		check(t, testServiceWithDatabase(t, database, cfg))
	})
}

func TestAgentTickHistoryRetention(t *testing.T) {
	testAgentTickDatabases(t, checkAgentTickHistoryRetention)
}

func TestAgentTickRuntimeSettings(t *testing.T) {
	testAgentTickDatabases(t, func(t *testing.T, s *Service) {
		ctx := t.Context()
		const interval = 20 * time.Minute
		setTickSettings(t, s, true, interval)
		select {
		case <-s.tickWake:
		default:
			t.Fatal("runtime settings did not wake the Tick scheduler")
		}
		if _, err := s.Clara.Ensure(ctx, "one"); err != nil {
			t.Fatal(err)
		}
		at := now()
		if err := s.initializeAgentTickSchedules(ctx, at); err != nil {
			t.Fatal(err)
		}
		setTickSettings(t, s, true, time.Hour)
		if applied, err := s.syncAgentTickSchedules(ctx, interval); err != nil || applied != time.Hour {
			t.Fatalf("extended interval = %s, %v", applied, err)
		}
		at += interval.Milliseconds()
		claim := requireTickClaim(t, s, "before-disable", at)
		if claim.input.Interval != time.Hour {
			t.Fatalf("claimed with stale interval %s", claim.input.Interval)
		}

		// Leave the scheduler's snapshot stale between the settings commit and publication.
		writer, err := runtimesettings.Open(ctx, s.DB)
		if err != nil {
			t.Fatal(err)
		}
		const shortened = 5 * time.Minute
		saved, err := writer.Update(ctx, audit.Actor{Identity: "one"}, writer.Current().Revision, func(next *runtimesettings.Values) error {
			next.Agent.TickEnabled = false
			next.Agent.TickInterval = shortened
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		result := tickResidentResult{Acted: true, tickOrganizationReport: tickOrganizationReport{NextAfter: interval}}
		if err := s.finishAgentTick(ctx, claim, result, nil, at); err != nil {
			t.Fatal(err)
		}
		if next, err := s.claimAgentTick(ctx, "one", "after-disable", at+time.Hour.Milliseconds()); err != nil || next != nil {
			t.Fatalf("claimed a disabled Tick: %+v, %v", next, err)
		}
		s.Settings.PublishCommitted(saved)
		status := requireTickStatus(t, s, 0, "committed", "organization_completed")
		if !status.Disabled || status.Paused || status.Running || status.Interval != shortened {
			t.Fatalf("disabled Tick status: %+v", status)
		}
		if applied, err := s.syncAgentTickSchedules(ctx, time.Hour); err != nil || applied != 0 {
			t.Fatalf("disabled interval = %s, %v", applied, err)
		}
		setTickSettings(t, s, true, time.Hour)
		if applied, err := s.syncAgentTickSchedules(ctx, 0); err != nil || applied != time.Hour {
			t.Fatalf("resumed interval = %s, %v", applied, err)
		}
		requireTickStatus(t, s, at+shortened.Milliseconds(), "committed", "organization_completed")
	})
}

func checkAgentTickHistoryRetention(t *testing.T, s *Service) {
	t.Helper()
	ctx := t.Context()
	settings, err := runtimesettings.Open(ctx, s.DB)
	if err != nil {
		t.Fatal(err)
	}
	s.Blobs.UseRuntimeSettings(settings)
	if _, err := settings.Update(ctx, audit.Actor{Identity: "one"}, settings.Current().Revision, func(next *runtimesettings.Values) error {
		next.Overrides.TickRetention = 3 * time.Hour
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	chat, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	timestamp := now()
	at := time.UnixMilli(timestamp)
	cutoff := at.Add(-s.Blobs.Limits().TickRetention).UnixMilli()
	owner, err := s.DB.ResidentAgent.Query().Where(residentagent.AccountIDEQ("one")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.Update().SetTickNextAt(cutoff - 100).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	old := requireTickClaim(t, s, "expired", cutoff-100)
	finishedAt := cutoff + 100
	if err := s.finishAgentTick(ctx, old, tickResidentResult{}, nil, finishedAt); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.Create().SetKey("heartbeat-message").SetConversationID(chat.ID).SetCreatedAt(finishedAt).
		SetTurnID(old.input.ID).SetRole("assistant").SetBody("Kept in chat").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Clara.Ensure(ctx, "two"); err != nil {
		t.Fatal(err)
	}
	otherID, err := s.DB.ResidentAgent.Query().Where(residentagent.AccountIDEQ("two")).OnlyID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		key                              string
		owner, scheduled, started, ended int64
		state                            agenttickrun.State
	}{
		{"boundary", owner.ID, cutoff, cutoff, cutoff + 100, agenttickrun.StateFailed},
		{"recent", owner.ID, timestamp - 200, timestamp - 100, timestamp, agenttickrun.StateDiscarded},
		{"legacy-expired", otherID, cutoff - 10, 0, cutoff - 1, agenttickrun.StateCommitted},
		{"running", otherID, cutoff - 200, cutoff - 100, 0, agenttickrun.StateRunning},
	} {
		if err := s.DB.AgentTickRun.Create().SetKey(fixture.key).SetAgentID(fixture.owner).
			SetTrigger(agenttickrun.TriggerScheduled).SetState(fixture.state).SetScheduledAt(fixture.scheduled).
			SetStartedAt(fixture.started).SetFinishedAt(fixture.ended).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	bulk := make([]*ent.AgentTickRunCreate, 0, tickRunPruneBatch)
	for index := range tickRunPruneBatch {
		bulk = append(bulk, s.DB.AgentTickRun.Create().SetKey(fmt.Sprintf("expired-%d", index)).SetAgentID(owner.ID).
			SetTrigger(agenttickrun.TriggerScheduled).SetState(agenttickrun.StateDiscarded).SetScheduledAt(cutoff-200).
			SetStartedAt(cutoff-100).SetFinishedAt(finishedAt))
	}
	if err := s.DB.AgentTickRun.CreateBulk(bulk...).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	status, err := s.ListAgentTicks(ctx, "one", 0)
	if err != nil || len(status.Runs) == 0 || status.Runs[0].ID != "recent" ||
		slices.ContainsFunc(status.Runs, func(row TickRun) bool { return row.ID == "expired" }) {
		t.Fatalf("history before physical cleanup: %+v, %v", status, err)
	}
	status, err = s.ListAgentTicks(ctx, "two", 0)
	if err != nil || !status.Running || len(status.Runs) != 1 || status.Runs[0].ID != "running" {
		t.Fatalf("unfinished run absent from history: %+v, %v", status, err)
	}
	for range 2 {
		if err := s.PruneAgentTickRuns(ctx, at); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.DB.AgentTickRun.Query().Order(agenttickrun.ByKey()).All(ctx)
	if err != nil || len(rows) != 3 || rows[0].Key != "boundary" || rows[1].Key != "recent" || rows[2].Key != "running" {
		t.Fatalf("history after physical cleanup: %+v, %v", rows, err)
	}
	countTest(t, 1, s.DB.Message.Query().Where(message.KeyEQ("heartbeat-message")))
	if next := requireTickClaim(t, s, "next-after-cleanup", timestamp); next.input.BaselineAt != finishedAt {
		t.Fatalf("heartbeat baseline after cleanup: %d, want %d", next.input.BaselineAt, finishedAt)
	}
}

func TestAgentTickSchedulerProcessesRequestedSubscription(t *testing.T) {
	s, _, at := testAgentTickOwner(t)
	ctx, stop := context.WithCancel(t.Context())
	requireTickClaim(t, s, "interrupted", at+s.Limits().TickInterval.Milliseconds())
	setTickSettings(t, s, false, time.Hour)
	follow, err := s.PutTickSubscription(ctx, "one", TickSubscription{Target: "go releases"})
	if err != nil {
		t.Fatal(err)
	}
	follow.Target = "go updates"
	if _, err := s.PutTickSubscription(ctx, "one", follow); err != nil {
		t.Fatal(err)
	}
	var worker sync.WaitGroup
	worker.Go(func() { s.RunAgentTicks(ctx) })
	t.Cleanup(func() {
		stop()
		worker.Wait()
	})
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	check := time.NewTicker(5 * time.Millisecond)
	defer check.Stop()
	for {
		status, err := s.ListAgentTicks(ctx, "one", 0)
		if err != nil {
			t.Fatal(err)
		}
		if status.Disabled && !status.Running {
			if status.NextAt != 0 || len(status.Runs) != 1 || status.Runs[0].Reason != "server_restarted" {
				t.Fatalf("startup recovery while disabled: %+v", status)
			}
			if claim, err := s.claimAgentTick(ctx, "one", "disabled-follow", now()); err != nil || claim != nil {
				t.Fatalf("claimed follow while disabled: %+v, %v", claim, err)
			}
			setTickSettings(t, s, true, time.Hour)
		} else if len(status.Runs) == 2 && !status.Running {
			run := status.Runs[0]
			if run.Trigger != "subscription" || run.State != "discarded" || run.Reason != "no_update" || run.WebReason != "" || run.OrganizationState != "unchanged" {
				t.Fatalf("unexpected completed Tick: %+v", run)
			}
			return
		}
		select {
		case <-timer.C:
			t.Fatalf("background Tick did not complete: %+v", status)
		case <-check.C:
		}
	}
}

func TestAgentTickOrganizationWithoutWeb(t *testing.T) {
	s, chat, _ := testAgentTickOwner(t)
	ctx := t.Context()
	submitTest(t, s, chat.ID, "Use a short greeting.", "steer")
	foreground := nextJob(t, s, chat.ID)
	if err := s.execute(ctx, foreground, s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	reply, err := s.DB.Message.Query().Where(message.TurnIDEQ(foreground.turn), message.RoleEQ("assistant")).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetMessageFeedback(ctx, "one", chat.ID, reply.Key, feedbackPositive); err != nil {
		t.Fatal(err)
	}
	initial, err := workingContext(ctx, s.DB.Client, chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutTickSubscription(ctx, "one", TickSubscription{Target: "go releases"}); err != nil {
		t.Fatal(err)
	}
	const preference = "When it fits, use a short greeting."
	writeTestMemory(t, s, preference)
	spy := &capturedPromptModel{}
	s.Model = spy
	claim := requireTickClaim(t, s, "offline-tick", now())
	s.executeAgentTick(ctx, ctx, claim)
	status, err := s.ListAgentTicks(ctx, "one", 0)
	if err != nil || len(status.Runs) != 1 {
		t.Fatalf("offline Tick history: %+v, %v", status, err)
	}
	result := status.Runs[0]
	if result.State != "discarded" || result.OrganizationState != "completed" ||
		result.OrganizationSummary != "Reviewed recent conversations and reply feedback." || result.WebReason != "" ||
		status.NextAt != result.FinishedAt+status.Interval.Milliseconds() {
		t.Fatalf("offline Tick: %+v", result)
	}
	if len(spy.calls) != 3 || !promptTool(spy.calls[0], "message_search") || !promptTool(spy.calls[0], "exec_command") || !promptTool(spy.calls[0], "spawn_agent") ||
		!strings.Contains(promptLayerText(spy.calls[0], model.MessageRoleUser), "This is your heartbeat") {
		t.Fatalf("offline Tick did not run with the personal Agent tools and prompt: %d model calls", len(spy.calls))
	}
	requirePromptText(t, promptLayerText(spy.calls[0], model.MessageRoleUser), preference)
	final, err := workingContext(ctx, s.DB.Client, chat.ID)
	if err != nil || final.Version != initial.Version || !bytes.Equal(final.History, initial.History) || !bytes.Equal(final.PromptWindow, initial.PromptWindow) {
		t.Fatalf("Tick changed chat working context: %+v, %v", final, err)
	}
	submitTest(t, s, chat.ID, "What did you learn?", "steer")
	foreground = nextJob(t, s, chat.ID)
	if err := s.execute(ctx, foreground, s.Clara.stream, s.Clara.checkReply); err != nil {
		t.Fatal(err)
	}
	call := spy.calls[3]
	requirePromptText(t, promptLayerText(call, model.MessageRoleUser), preference)
	if promptTool(call, reportTickToolName) || strings.Contains(promptLayerText(call, model.MessageRoleUser), "This is your heartbeat") {
		t.Fatal("Tick-specific tool or request survived into the foreground chat")
	}
}

func TestAgentTickConfiguredDeadline(t *testing.T) {
	s, _, at := testAgentTickOwner(t)
	ctx := t.Context()
	settings, err := runtimesettings.Open(ctx, s.DB)
	if err != nil {
		t.Fatal(err)
	}
	s.Blobs.UseRuntimeSettings(settings)
	const timeout = 45 * time.Second
	if _, err := settings.Update(ctx, audit.Actor{Identity: "one"}, settings.Current().Revision, func(v *runtimesettings.Values) error {
		v.Overrides.TickTimeout = timeout
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	claim := requireTickClaim(t, s, "tick-deadline", at+s.Limits().TickInterval.Milliseconds())
	var deadline time.Time
	s.Model = &capturedPromptModel{reply: func(ctx context.Context, _ model.Call, _ int) (model.StreamResponse, error) {
		deadline, _ = ctx.Deadline()
		return residentTextStream(""), nil
	}}
	earliest := time.Now().Add(timeout)
	s.executeAgentTick(ctx, ctx, claim)
	if deadline.Before(earliest) || deadline.After(time.Now().Add(timeout)) {
		t.Fatalf("model deadline %v, expected %v after start", deadline, timeout)
	}
}
