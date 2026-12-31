package messaging_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/ent/cloud/turninput"
	"clara/internal/selected/agent/cloud/agenttest"
)

func TestClaraChannelTypingTracksRun(t *testing.T) {
	for _, test := range []struct {
		name  string
		state run.State
	}{
		{name: "stopped", state: run.StateStopped},
		{name: "completed", state: run.StateCompleted},
	} {
		t.Run(test.name, func(t *testing.T) {
			const owner, binding = "one", "typing-binding"
			ctx := t.Context()
			s := agenttest.New(t)
			clara, err := s.Conversations.Ensure(ctx, owner)
			if err != nil {
				t.Fatal(err)
			}
			credential := []byte("typing-credential")
			if err := s.DB.ChannelBinding.Create().SetID(binding).SetAccountID(owner).SetPlatform("telegram").SetPeer("10").
				SetCredential(credential).SetCredentialHash("typing-hash").SetEnabled(true).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			turn, err := s.Conversations.SendChannel(ctx, owner, clara.ID, "channel input", "typing-input", binding, "reply", credential, nil, nil, nil)
			if err != nil || turn == "" {
				t.Fatalf("channel input did not create a run: %q, %v", turn, err)
			}

			unblock := make(chan struct{})
			release := sync.OnceFunc(func() { close(unblock) })
			fixture := &agenttest.StoppingModel{Entered: make(chan context.Context, 4), Release: unblock}
			s.Model = fixture
			t.Cleanup(func() {
				release()
				s.Workers.WaitResident()
			})
			type typingObservation struct {
				ctx           context.Context
				account, turn string
				delivered     bool
				err           error
			}
			started := make(chan typingObservation, 1)
			stopped := make(chan error, 1)
			s.ChannelTyping = func(ctx context.Context, account, turn string) {
				delivered, err := s.DB.TurnInput.Query().Where(turninput.TurnIDEQ(turn), turninput.DeliveredEQ(true),
					turninput.HasMessageWith(message.RoleEQ("channel"), message.ChannelIDEQ(binding))).Exist(ctx)
				select {
				case started <- typingObservation{ctx: ctx, account: account, turn: turn, delivered: delivered, err: err}:
				case <-ctx.Done():
					return
				}
				<-ctx.Done()
				select {
				case stopped <- ctx.Err():
				default:
				}
			}
			if err := s.Workers.DispatchResident(ctx); err != nil {
				t.Fatal(err)
			}
			agenttest.WaitStoppingModel(t, fixture)
			select {
			case got := <-started:
				if got.account != owner || got.turn != turn || !got.delivered || got.err != nil || got.ctx.Err() != nil {
					t.Fatalf("typing hook did not see an active run with committed channel input: %+v", got)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("typing hook did not start")
			}
			if test.state == run.StateStopped {
				if err := s.Conversations.Stop(ctx, owner, clara.ID, false, turn); err != nil {
					t.Fatal(err)
				}
			} else {
				release()
			}
			select {
			case err := <-stopped:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("typing context ended unexpectedly: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("typing hook still active after run %s", test.name)
			}
			release()
			s.Workers.WaitResident()
			finished, err := s.DB.Run.Get(ctx, turn)
			if err != nil || finished.State != test.state {
				t.Fatalf("run did not settle as %s: %v, %v", test.state, finished, err)
			}
		})
	}
}
