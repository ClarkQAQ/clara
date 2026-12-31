package scheduler_test

import (
	"context"
	"errors"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/host"
)

func TestRuntimesShareExecutionAndAccountLimits(t *testing.T) {
	s := agenttest.New(t)
	s.MaxTurns = 1
	ctx := context.Background()
	ordinary, err := s.Conversations.Create(ctx, "one", "ordinary", false)
	if err != nil {
		t.Fatal(err)
	}
	resident, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, ordinary.ID, "ordinary input", "steer")
	agenttest.SubmitTest(t, s, resident.ID, "resident input", "steer")
	ordinaryJob := agenttest.NextJob(t, s, ordinary.ID)
	residentJob := agenttest.NextJob(t, s, resident.ID)
	_, cancel, ok := s.Scheduler.Acquire(ctx, ordinaryJob.Identity)
	if !ok {
		t.Fatal("ordinary runtime could not acquire slot")
	}
	if _, _, ok := s.Scheduler.Acquire(ctx, residentJob.Identity); ok {
		t.Fatal("resident runtime exceeded shared limit")
	}
	s.Scheduler.Release(ordinaryJob.Identity, cancel)
	_, cancel, ok = s.Scheduler.Acquire(ctx, residentJob.Identity)
	if !ok {
		t.Fatal("resident runtime did not receive released slot")
	}
	s.Scheduler.Release(residentJob.Identity, cancel)
	s.QuotaConcurrentTurns = 2
	extra, err := s.Conversations.Create(ctx, "one", "extra", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", extra.ID, chats.SubmitInput{Text: "over quota"}); !errors.Is(err, host.ErrBusy) {
		t.Fatalf("account quota excluded one runtime: %v", err)
	}
}
