package auth

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/run"
	"clara/internal/config"
	"clara/internal/selected/audit/cloud"
	"clara/internal/testutil"
)

func TestDelegationIsSingleUseAndKeepsOriginalActor(t *testing.T) {
	ctx := context.Background()
	root, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	s := Service{DB: root, Config: config.Env{Registration: true, SecretsConfigKey: testutil.SecretsConfigKey}}
	admin, err := s.Register(ctx, "owner@example.test", "owner-password")
	if err != nil {
		t.Fatal(err)
	}
	target, err := s.Register(ctx, "second@example.test", "second-password")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Promote(ctx, target.Email); err != nil {
		t.Fatal(err)
	}
	token, err := s.Issue(ctx, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	link, expires, err := s.Grant(ctx, "Bearer "+token, target.ID)
	if err != nil || expires <= time.Now().UnixMilli() {
		t.Fatalf("grant: %v", err)
	}
	var redeemed string
	var calls atomic.Int32
	var wait sync.WaitGroup
	for range 8 {
		wait.Go(func() {
			account, value, err := s.Redeem(ctx, link)
			if errors.Is(err, ErrCredentials) {
				return
			}
			if err != nil || !account.Admin || account.ID != target.ID {
				t.Errorf("redeem: %v %v", account, err)
				return
			}
			if calls.Add(1) == 1 {
				redeemed = value
			}
		})
	}
	wait.Wait()
	if calls.Load() != 1 {
		t.Fatalf("successful redemptions: %d", calls.Load())
	}
	pending, _, err := s.Grant(ctx, "Bearer "+token, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PruneCredentials(ctx, time.Now().AddDate(1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Redeem(ctx, pending); !errors.Is(err, ErrCredentials) {
		t.Fatalf("expired grant was not pruned: %v", err)
	}
	bearer := "Bearer " + redeemed
	value, err := s.Authenticate(ctx, bearer)
	if err != nil || !value.Admin {
		t.Fatalf("delegated administrator rejected: %v", err)
	}
	actor, err := s.Actor(ctx, bearer, target.ID)
	if err != nil || actor.Origin != admin.ID || actor.Identity != target.ID {
		t.Fatalf("wrong provenance %+v: %v", actor, err)
	}
	next, _, err := s.Grant(ctx, bearer, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Revoke(ctx, bearer); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Redeem(ctx, next); !errors.Is(err, ErrCredentials) {
		t.Fatalf("revoked issuer grant: %v", err)
	}
	var raw strings.Builder
	err = audit.Entries(ctx, root, audit.Filter{}, -1, func(entry audit.Entry) error {
		raw.WriteString(string(entry.Details))
		return nil
	})
	if err != nil || strings.Contains(raw.String(), link) || strings.Contains(raw.String(), redeemed) {
		t.Fatalf("audit contained a credential: %v", err)
	}
}

func TestAccountChangesRevokeCredentialsAndDeleteOwners(t *testing.T) {
	ctx := context.Background()
	root, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	s := Service{DB: root, Config: config.Env{Registration: true, SecretsConfigKey: testutil.SecretsConfigKey}}
	admin, err := s.Register(ctx, "owner@example.test", "owner-password")
	if err != nil {
		t.Fatal(err)
	}
	member, err := s.Register(ctx, "member@example.test", "member-password")
	if err != nil {
		t.Fatal(err)
	}
	actor := audit.Actor{Identity: admin.ID}
	if _, err := s.Edit(ctx, actor, Edit{ID: admin.ID, Email: admin.Email, Enabled: true}); !errors.Is(err, ErrProtected) {
		t.Fatalf("self-demotion: %v", err)
	}
	session, err := s.Issue(ctx, member.ID)
	if err != nil {
		t.Fatal(err)
	}
	key, _, err := s.RotateKey(ctx, audit.Actor{Identity: member.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Edit(ctx, actor, Edit{ID: member.ID, Email: member.Email, Password: "replacement-password"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, "Bearer "+session); !errors.Is(err, ErrCredentials) {
		t.Fatalf("disabled session: %v", err)
	}
	if _, err := s.AuthenticateKey(ctx, "Bearer "+key); !errors.Is(err, ErrCredentials) {
		t.Fatalf("disabled API key: %v", err)
	}
	queued := make(chan struct{})
	commit := make(chan struct{})
	writeDone := make(chan error, 1)
	go func() {
		writeDone <- root.Write(ctx, func(tx *ent.Tx) error {
			defer close(queued)
			if _, err := root.LockAccount(ctx, tx, member.ID); err != nil {
				return err
			}
			if err := tx.Conversation.Create().SetID("c").SetAccountID(member.ID).SetTitle("test").
				SetKind(conversation.KindOrdinary).SetUpdatedAt(0).Exec(ctx); err != nil {
				return err
			}
			if err := tx.Run.Create().SetID("t").SetConversationID("c").SetKind(run.KindOrdinary).
				SetState(run.StateQueued).SetSequence(1).SetStartedAt(0).Exec(ctx); err != nil {
				return err
			}
			queued <- struct{}{}
			<-commit
			return nil
		})
	}()
	<-queued
	deletion := make(chan error, 1)
	go func() { deletion <- s.Delete(ctx, actor, member.ID) }()
	close(commit)
	if err := <-writeDone; err != nil {
		t.Fatal(err)
	}
	if err := <-deletion; !errors.Is(err, ErrBusy) {
		t.Fatalf("deleted account with active turn: %v", err)
	}
	if err := root.Run.UpdateOneID("t").SetState(run.StateCompleted).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, actor, member.ID); err != nil {
		t.Fatal(err)
	}
	if err := root.Conversation.Create().SetID("late").SetAccountID(member.ID).SetTitle("test").
		SetKind(conversation.KindOrdinary).SetUpdatedAt(0).Exec(ctx); !ent.IsConstraintError(err) {
		t.Fatalf("late write did not fail the owner constraint: %v", err)
	}
	if count, err := root.Conversation.Query().Count(ctx); err != nil || count != 0 {
		t.Fatalf("orphan conversations: %d %v", count, err)
	}
}
