package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"clara/pkg/model"
	"clara/pkg/util/errs"
)

func TestQueueToolAndFinalBoundaries(t *testing.T) {
	for _, tools := range []bool{false, true} {
		t.Run(fmt.Sprintf("tools=%t", tools), func(t *testing.T) {
			ctx := t.Context()
			store := NewMemoryStore()
			s := &Session{store: store, state: State{ID: "s", ActiveRun: "r"}, changed: make(chan struct{})}
			r := &Run{ctx: ctx, ID: "r", session: s}
			s.active = r
			for i := range 35 {
				input := model.NewUserMessage(fmt.Sprintf("input-%d", i))
				if err := r.queue(input, i == 0 || i >= 3); err != nil {
					t.Fatal(err)
				}
			}
			q := s.InputQueue()
			if len(s.Messages()) != 0 || len(q.Pending) != 35 || q.Pending[0].ID == "" {
				t.Fatal("invalid queue before delivery")
			}
			last := q.Pending[len(q.Pending)-1]
			if _, err := s.Withdraw(ctx, last.ID, q.Version); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Withdraw(ctx, last.ID, q.Version); !errors.Is(err, errs.ErrConflict) {
				t.Fatalf("double claim: %v", err)
			}
			order := func(messages []model.Message) []int {
				var indexes []int
				for _, m := range messages {
					n := slices.IndexFunc(q.Pending, func(p QueuedInput) bool { return p.ID == m.Metadata.SubmissionID })
					if n < 0 || n >= 34 {
						t.Fatalf("unexpected delivery %#v", m.Metadata)
					}
					indexes = append(indexes, n)
				}
				return indexes
			}
			var want []int
			for i := range 34 {
				if tools && (i == 1 || i == 2) {
					continue
				}
				want = append(want, i)
			}
			if tools {
				got, err := r.drain(nil, false)
				if err != nil || !slices.Equal(order(got), []int{1, 2}) {
					t.Fatalf("boundary %v %v", order(got), err)
				}
			}
			got, err := r.drain(nil, true)
			if err != nil || !slices.Equal(order(got), want) {
				t.Fatalf("final %v %v", order(got), err)
			}
			for _, m := range got {
				if m.Metadata.TurnID == "" || m.Metadata.TurnID == r.ID || m.Metadata.TurnID != got[0].Metadata.TurnID {
					t.Fatal("different followup turns")
				}
			}
			if _, err := s.Withdraw(ctx, q.Pending[0].ID, s.InputQueue().Version); !errors.Is(err, errs.ErrConflict) {
				t.Fatal("claimed delivered input")
			}
			loaded, err := store.Load(ctx, s.ID())
			if err != nil || len(loaded.Queued) != 0 || len(loaded.Messages) != 34 {
				t.Fatalf("checkpoint: %d %v", len(loaded.Messages), err)
			}
		})
	}
}

type rejectDeliveryStore struct{ Store }

func (s rejectDeliveryStore) Save(ctx context.Context, state State) error {
	if len(state.Messages) > 0 {
		return errors.New("save delivery failed")
	}
	return s.Store.Save(ctx, state)
}

func TestQueueDeliveryRollback(t *testing.T) {
	ctx := t.Context()
	s := &Session{store: rejectDeliveryStore{NewMemoryStore()}, state: State{ID: "s", ActiveRun: "r"}, changed: make(chan struct{})}
	r := &Run{ctx: ctx, ID: "r", session: s}
	s.active = r
	if err := r.Steer(model.NewUserMessage("held")); err != nil {
		t.Fatal(err)
	}
	q := s.InputQueue()
	if _, err := r.drain(nil, false); err == nil {
		t.Fatal("failed store delivered input")
	}
	if len(s.Messages()) != 0 || len(s.state.Events) != 0 || len(s.InputQueue().Pending) != 1 {
		t.Fatal("partial delivery")
	}
	if _, err := s.Withdraw(ctx, q.Pending[0].ID, q.Version); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryStoreKeepsAllSessions(t *testing.T) {
	store := NewMemoryStore()
	for i := range 1025 {
		if err := store.Save(t.Context(), State{ID: fmt.Sprint(i), Revision: 1}); err != nil {
			t.Fatalf("session %d: %v", i, err)
		}
	}
	for _, id := range []string{"0", "1024"} {
		if state, err := store.Load(t.Context(), id); err != nil || state.ID != id {
			t.Fatalf("missing session %s: %v", id, err)
		}
	}
}
