package recovery_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/channelinput"
	"clara/ent/cloud/contextoperation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/compaction"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
)

func TestStoppingTurnWaitsForWorker(t *testing.T) {
	for _, name := range []string{"ordinary", "manager", "resident", "resident pause"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			clara := name == "resident" || name == "resident pause"
			c, err := s.Conversations.Create(ctx, "one", "stop", clara)
			if err != nil {
				t.Fatal(err)
			}
			unblock := make(chan struct{})
			release := sync.OnceFunc(func() { close(unblock) })
			fixture := &agenttest.StoppingModel{Entered: make(chan context.Context, 1), Release: unblock}
			s.Model = fixture
			dispatch, wait := s.Workers.Dispatch, s.Background.Wait
			if clara {
				dispatch, wait = s.Workers.DispatchResident, s.Workers.WaitResident
			}
			t.Cleanup(func() {
				release()
				wait()
			})
			first := agenttest.SubmitTest(t, s, c.ID, "first", "steer")
			if err := dispatch(ctx); err != nil {
				t.Fatal(err)
			}
			modelContext := agenttest.WaitStoppingModel(t, fixture)
			queued := agenttest.SubmitTest(t, s, c.ID, "queued", "queue")
			if err := s.Conversations.Stop(ctx, "one", c.ID, false, "stale-turn"); err != nil {
				t.Fatal(err)
			}
			if name == "resident pause" {
				if _, err := s.Conversations.ControlClara(ctx, "one", c.ID, "pause"); err != nil {
					t.Fatal(err)
				}
			} else if err := s.Conversations.Stop(ctx, "one", c.ID, name == "manager", first.TurnID); err != nil {
				t.Fatal(err)
			}
			agenttest.WaitStoppingCancellation(t, modelContext)
			if err := s.Conversations.Stop(ctx, "one", c.ID, false, first.TurnID); err != nil {
				t.Fatal(err)
			}
			wantUserStops := 0
			if name == "ordinary" {
				wantUserStops = 1
			}
			agenttest.CountTest(t, wantUserStops, s.DB.Event.Query().Where(event.TurnIDEQ(first.TurnID), event.KindEQ(chats.UserStopEvent)))
			current, err := s.DB.Run.Get(ctx, first.TurnID)
			if err != nil || current.State != run.StateStopping || current.FinishedAt != 0 {
				t.Fatalf("run was finalized before the worker returned: %v, %v", current, err)
			}
			q := agenttest.QueueTest(t, s, c.ID)
			explicit := name == "ordinary" || name == "resident"
			if explicit {
				if !q.Paused || len(q.Messages) != 0 || len(q.Returned) != 1 || q.Returned[0] != queued.MessageID {
					t.Fatalf("unclaimed stopped input: %+v", q)
				}
			} else if !q.Paused || len(q.Messages) != 1 || q.Messages[0].ID != queued.MessageID {
				t.Fatalf("stop did not preserve the queue: %+v", q)
			}
			for _, action := range []string{"resume", "steer"} {
				if _, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, queued.MessageID, action, q.Version); !errors.Is(err, host.ErrBusy) {
					t.Fatalf("queue action %s during stop: %v", action, err)
				}
			}
			if _, err := s.Conversations.Submit(ctx, "one", c.ID, chats.SubmitInput{Text: "next", Mode: "queue"}); !errors.Is(err, host.ErrBusy) {
				t.Fatalf("browser send during stop: %v", err)
			}
			if clara {
				if _, err := s.Conversations.ControlClara(ctx, "one", c.ID, "restart"); !errors.Is(err, host.ErrBusy) {
					t.Fatalf("resident restart during stop: %v", err)
				}
				turn, err := s.Conversations.Enqueue(ctx, "one", c.ID, "automation", "background", "stop-background")
				if err != nil || turn != "" {
					t.Fatalf("background event attached during stop: %q, %v", turn, err)
				}
			}
			if err := dispatch(ctx); err != nil {
				t.Fatal(err)
			}
			count, err := s.DB.Run.Query().Where(run.ConversationIDEQ(c.ID)).Count(ctx)
			if err != nil || count != 1 {
				t.Fatalf("another turn started during stop: %d, %v", count, err)
			}
			release()
			wait()
			current, err = s.DB.Run.Get(ctx, first.TurnID)
			if err != nil || current.State != run.StateStopped || current.FinishedAt == 0 {
				t.Fatalf("run did not settle after the worker returned: %v, %v", current, err)
			}
			if name == "resident pause" {
				if _, err := s.Conversations.ControlClara(ctx, "one", c.ID, "restart"); err != nil {
					t.Fatal(err)
				}
			} else {
				if explicit {
					agenttest.SubmitTest(t, s, c.ID, "after stop", "queue")
				}
				q = agenttest.QueueTest(t, s, c.ID)
				if _, err := s.Conversations.ChangeQueue(ctx, "one", c.ID, queued.MessageID, "resume", q.Version); err != nil {
					t.Fatal(err)
				}
			}
			s.Model = demo.Fixture{}
			if err := dispatch(ctx); err != nil {
				t.Fatal(err)
			}
			wait()
			latest, err := s.DB.Run.Query().Where(run.ConversationIDEQ(c.ID), run.IDNEQ(first.TurnID)).Only(ctx)
			if err != nil || latest.State != run.StateCompleted {
				t.Fatalf("follow-up did not complete: %v, %v", latest, err)
			}
		})
	}
}

func TestManualContextStoppingWaitsForWorker(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	c, before := agenttest.SeedManualContext(t, s, false)
	unblock := make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	fixture := &agenttest.StoppingModel{Entered: make(chan context.Context, 1), Release: unblock}
	s.Model = fixture
	t.Cleanup(func() {
		release()
		s.Context.CloseContextWork()
	})
	done := make(chan error, 1)
	go func() { done <- s.Context.Compress(ctx, "one", c.ID) }()
	modelContext := agenttest.WaitStoppingModel(t, fixture)
	operation, err := s.DB.ContextOperation.Query().Where(runevents.ManualContextOperation(c.ID)...).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Context.Stop(ctx, "one", c.ID, operation.Key); err != nil {
		t.Fatal(err)
	}
	agenttest.WaitStoppingCancellation(t, modelContext)
	current, err := s.DB.ContextOperation.Get(ctx, operation.ID)
	if err != nil || current.State != contextoperation.StateStopping || current.FinishedAt != 0 {
		t.Fatalf("operation finalized before the worker returned: %v, %v", current, err)
	}
	if _, err := s.Conversations.Submit(ctx, "one", c.ID, chats.SubmitInput{Text: "after stop"}); !errors.Is(err, host.ErrBusy) {
		t.Fatalf("submit during context stop: %v", err)
	}
	release()
	agenttest.FinishedRun(t, done)
	current, err = s.DB.ContextOperation.Get(ctx, operation.ID)
	if err != nil || current.State != contextoperation.StateStopped || current.FinishedAt == 0 {
		t.Fatalf("context stop did not settle after the worker returned: %v, %v", current, err)
	}
	working, err := chatlog.WorkingContext(ctx, s.DB.Client, c.ID)
	if err != nil || string(working.History) != string(before) {
		t.Fatalf("stale context operation committed its summary: %s, %v", working.History, err)
	}
}

func TestRecoverStoppingWorkKeepsChannelInputQueued(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	c, err := s.Conversations.Create(ctx, "one", "stop", true)
	if err != nil {
		t.Fatal(err)
	}
	first := agenttest.SubmitTest(t, s, c.ID, "first", "steer")
	j := agenttest.NextJob(t, s, c.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("start turn: %v, %v", state, err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	other, _ := agenttest.SeedManualContext(t, s, false)
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		if err := s.Conversations.BeginTurnStop(ctx, tx, j, run.StateRunning); err != nil {
			return err
		}
		if err := compaction.InsertContextOperation(ctx, s.DB, tx, other.ID, "", "restart-stop", "compress"); err != nil {
			return err
		}
		operation, err := tx.ContextOperation.Query().Where(contextoperation.KeyEQ("restart-stop")).Only(ctx)
		if err != nil {
			return err
		}
		return s.Context.BeginContextStop(ctx, tx, other.ID, operation)
	})
	if err != nil {
		t.Fatal(err)
	}
	credential := []byte("credential")
	if err := s.DB.ChannelBinding.Create().SetID("stop-binding").SetAccountID("one").SetPlatform("telegram").SetPeer("peer").
		SetCredential(credential).SetCredentialHash("stop-hash").SetEnabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		turn, err := s.Conversations.SendChannel(ctx, "one", c.ID, "channel input", "stop-channel", "stop-binding", "reply", credential, nil, nil, nil)
		if err != nil || turn != "" {
			t.Fatalf("channel input attached during stop: %q, %v", turn, err)
		}
	}
	restarted := agent.New(s.DB, s.Blobs, s.Devices, s.Model, s.MaxTurns, s.Log)
	for range 2 {
		if err := restarted.Scheduler.RecoverStoppingTurns(ctx); err != nil {
			t.Fatal(err)
		}
		if err := restarted.Context.Recover(ctx); err != nil {
			t.Fatal(err)
		}
	}
	old, err := s.DB.Run.Get(ctx, first.TurnID)
	if err != nil || old.State != run.StateStopped {
		t.Fatalf("stopping turn was not finalized at startup: %v, %v", old, err)
	}
	operation, err := s.DB.ContextOperation.Query().Where(contextoperation.KeyEQ("restart-stop")).Only(ctx)
	if err != nil || operation.State != contextoperation.StateStopped {
		t.Fatalf("stopping context operation was not finalized at startup: %v, %v", operation, err)
	}
	q := agenttest.QueueTest(t, s, c.ID)
	if !q.Paused || len(q.Messages) != 1 || q.Messages[0].Text != "channel input" {
		t.Fatalf("queued channel input not recovered: %+v", q)
	}
	if _, err := restarted.Conversations.ChangeQueue(ctx, "one", c.ID, "", "resume", q.Version); err != nil {
		t.Fatal(err)
	}
	if err := restarted.Conversations.PromoteQueues(ctx); err != nil {
		t.Fatal(err)
	}
	current := agenttest.NextJob(t, restarted, c.ID)
	message, err := chatlog.ReplyMessage(ctx, s.DB.Client, c.ID, q.Messages[0].ID)
	if err != nil || message.TurnID != current.Turn {
		t.Fatalf("queued channel input was not attached: %v, %v", message, err)
	}
	input, err := s.DB.ChannelInput.Query().Where(channelinput.MessageIDEQ(message.ID)).Only(ctx)
	if err != nil || input.ReplyKey != "reply" || input.BindingID != "stop-binding" {
		t.Fatalf("channel receipt was not preserved: %v, %v", input, err)
	}
}
