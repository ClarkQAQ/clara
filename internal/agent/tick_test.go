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

	"clara/internal/db/ent"
	"clara/internal/db/ent/agenttickrun"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/residentagent"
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

func requireTickClaim(t *testing.T, s *Service, key string, at int64) *tickClaim {
	t.Helper()
	claim, err := s.claimAgentTick(t.Context(), "one", key, at)
	if err != nil || claim == nil {
		t.Fatalf("claim %s: %v", key, err)
	}
	return claim
}

func requireTickStatus(t *testing.T, s *Service, nextAt, version int64, state, reason string) TickStatus {
	t.Helper()
	status, err := s.ListAgentTicks(t.Context(), "one", 0)
	if err != nil || status.NextAt != nextAt || status.ContextVersion != version || len(status.Runs) == 0 ||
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
	status = requireTickStatus(t, s, finish+quiet.NextAfter.Milliseconds(), 0, "discarded", "no_update")
	if status.Memory != "" || status.Runs[0].OrganizationSummary != quiet.Summary || status.Runs[0].WebReason != "" {
		t.Fatalf("quiet Tick committed a snapshot or missed its summary: %+v", status)
	}

	second := requireTickClaim(t, s, "tick-2", status.NextAt)
	if second.input.BaselineAt != finish {
		t.Fatalf("next Tick references %d instead of the previous completion at %d", second.input.BaselineAt, finish)
	}
	finish = status.NextAt + 250
	memory := "Prefer concise troubleshooting steps.\nInclude a reproduction when relevant."
	retained := tickResidentResult{
		Memory: &memory, MemoryReason: "Recorded a reply preference.",
		tickOrganizationReport: tickOrganizationReport{NextAfter: 2 * status.Interval},
	}
	for range 2 {
		if err := s.finishAgentTick(ctx, second, retained, nil, finish); err != nil {
			t.Fatal(err)
		}
	}
	status = requireTickStatus(t, s, finish+status.Interval.Milliseconds(), 1, "committed", "organization_completed")
	if status.Memory != memory || status.Runs[0].OrganizationSummary != retained.MemoryReason || len(status.Runs) != 2 {
		t.Fatalf("Tick did not commit once: %+v", status)
	}

	third := requireTickClaim(t, s, "tick-3", status.NextAt)
	finish = status.NextAt + 500
	stagedMemory := "Uncommitted update."
	staged := tickResidentResult{
		Memory: &stagedMemory, MemoryReason: "Uncommitted memory reason.",
		tickOrganizationReport: tickOrganizationReport{Summary: "Uncommitted summary.", NextAfter: time.Minute},
	}
	if err := s.finishAgentTick(ctx, third, staged, context.DeadlineExceeded, finish); err != nil {
		t.Fatal(err)
	}
	status = requireTickStatus(t, s, finish+status.Interval.Milliseconds(), 1, "failed", "timeout")
	if status.Memory != memory || status.Runs[0].OrganizationSummary != "" {
		t.Fatalf("failed Tick replaced memory: %+v", status)
	}

	fourth := requireTickClaim(t, s, "tick-4", status.NextAt)
	finish = status.NextAt + 500
	reformatted := "  " + strings.ReplaceAll(memory, "\n", "\r\n") + "\n"
	if err := s.finishAgentTick(ctx, fourth, tickResidentResult{Memory: &reformatted, MemoryReason: "Reformatted."}, nil, finish); err != nil {
		t.Fatal(err)
	}
	status = requireTickStatus(t, s, finish+status.Interval.Milliseconds(), 1, "discarded", "no_update")
	if status.Memory != memory || status.Runs[0].OrganizationSummary != "" {
		t.Fatalf("whitespace created a memory revision: %+v", status)
	}

	fifth := requireTickClaim(t, s, "tick-5", status.NextAt)
	finish = status.NextAt + 500
	cleared := ""
	if err := s.finishAgentTick(ctx, fifth, tickResidentResult{Memory: &cleared, MemoryReason: "Withdrawn preference."}, nil, finish); err != nil {
		t.Fatal(err)
	}
	status = requireTickStatus(t, s, finish+status.Interval.Milliseconds(), 2, "committed", "organization_completed")
	if status.Memory != "" || status.Runs[0].OrganizationState != "completed" || status.Runs[0].OrganizationSummary != "Withdrawn preference." {
		t.Fatalf("Tick did not clear memory: %+v", status)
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
	status := requireTickStatus(t, s, at+1, 0, "discarded", "no_update")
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
	status = requireTickStatus(t, s, at+2, 0, "interrupted", "execution_interrupted")
	retry := requireTickClaim(t, s, "follow-retry", status.NextAt)
	if len(retry.input.PendingFollows) != len(ids) {
		t.Fatalf("interrupted Tick consumed pending follows: %+v", retry.input.PendingFollows)
	}
	if err := s.finishAgentTick(ctx, retry, result, context.DeadlineExceeded, at+3); err != nil {
		t.Fatal(err)
	}
	status = requireTickStatus(t, s, at+3+status.Interval.Milliseconds(), 0, "failed", "timeout")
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
	s, _, at := testAgentTickOwner(t)
	ctx := t.Context()
	s.TickInterval = 10 * time.Minute
	if err := s.capAgentTickSchedules(ctx); err != nil {
		t.Fatal(err)
	}
	status, err := s.ListAgentTicks(ctx, "one", 0)
	if err != nil || status.Interval != s.TickInterval || status.NextAt != at+s.TickInterval.Milliseconds() {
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
	status = requireTickStatus(t, s, 0, 0, "running", "")
	if claimed.Load() != 1 || !status.Running {
		t.Fatalf("concurrent Tick claim count %d, status %+v", claimed.Load(), status)
	}
	if err := s.recoverAgentTicks(ctx, at+100); err != nil {
		t.Fatal(err)
	}
	status = requireTickStatus(t, s, at+100+s.TickInterval.Milliseconds(), 0, "interrupted", "server_restarted")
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
}

func TestAgentTickSchedulerProcessesRequestedSubscription(t *testing.T) {
	s, _, _ := testAgentTickOwner(t)
	ctx, stop := context.WithCancel(t.Context())
	var worker sync.WaitGroup
	worker.Go(func() { s.RunAgentTicks(ctx) })
	t.Cleanup(func() {
		stop()
		worker.Wait()
	})
	if _, err := s.PutTickSubscription(ctx, "one", TickSubscription{Target: "go releases"}); err != nil {
		t.Fatal(err)
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	check := time.NewTicker(5 * time.Millisecond)
	defer check.Stop()
	for {
		status, err := s.ListAgentTicks(ctx, "one", 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(status.Runs) != 0 && !status.Running {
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
	spy := &capturedPromptModel{}
	s.Model = spy
	claim := requireTickClaim(t, s, "offline-tick", now())
	s.executeAgentTick(ctx, ctx, claim)
	status, err := s.ListAgentTicks(ctx, "one", 0)
	if err != nil || status.ContextVersion != 1 || !strings.Contains(status.Memory, "Example preference") || len(status.Runs) != 1 {
		t.Fatalf("offline Tick memory: %+v, %v", status, err)
	}
	result := status.Runs[0]
	if result.State != "committed" || result.OrganizationState != "completed" ||
		result.OrganizationSummary != "Reviewed recent conversations and reply feedback." || result.WebReason != "" ||
		status.NextAt != result.FinishedAt+status.Interval.Milliseconds() {
		t.Fatalf("offline Tick: %+v", result)
	}
	if len(spy.calls) != 3 || !promptTool(spy.calls[0], "message_search") || !promptTool(spy.calls[0], "exec_command") || !promptTool(spy.calls[0], "spawn_agent") ||
		!strings.Contains(promptLayerText(spy.calls[0], model.MessageRoleUser), "This is your heartbeat") {
		t.Fatalf("offline Tick did not run with the personal Agent tools and prompt: %d model calls", len(spy.calls))
	}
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
	requirePromptText(t, promptLayerText(call, model.MessageRoleUser), "Example preference")
	if promptTool(call, reportTickToolName) || promptTool(call, updateHeartbeatMemoryToolName) || strings.Contains(promptLayerText(call, model.MessageRoleUser), "This is your heartbeat") {
		t.Fatal("Tick-specific tool or request survived into the foreground chat")
	}
}
