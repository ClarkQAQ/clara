package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clara-cloud/internal/audit"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
)

func TestDelegationIsSingleUseAndKeepsOriginalActor(t *testing.T) {
	ctx := context.Background()
	root, err := db.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	s := Service{DB: root, Config: config.Env{Registration: true, SessionTTL: time.Hour}}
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
			if err != nil || account.Admin == 0 || account.ID != target.ID {
				t.Errorf("redeem: %v %v", account.ID, err)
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
	bearer := "Bearer " + redeemed
	value, err := s.Authenticate(ctx, bearer)
	if err != nil || value.Admin == 0 {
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
	root, err := db.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	s := Service{DB: root, Config: config.Env{Registration: true, SessionTTL: time.Hour}}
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
	conversations := root.For(db.Conversations)
	queued := make(chan struct{})
	commit := make(chan struct{})
	writeDone := make(chan error, 1)
	go func() {
		writeDone <- conversations.Transaction(ctx, func(tx *sql.Tx) error {
			defer close(queued)
			_, err := tx.ExecContext(ctx, "INSERT INTO conversations(id,account_id,title,kind,updated_at) VALUES('c',?,'test','ordinary',0)", member.ID)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, "INSERT INTO turns(id,conversation_id,state,started_at) VALUES('t','c','queued',0)")
			if err != nil {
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
	if _, err := conversations.ExecContext(ctx, "UPDATE turns SET state='completed'"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, actor, member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := conversations.ExecContext(ctx, "INSERT INTO conversations(id,account_id,title,kind,updated_at) VALUES('late',?,'test','ordinary',0)", member.ID); err == nil {
		t.Fatal("late write resurrected owner")
	}
	var count int
	if err := conversations.QueryRowContext(ctx, "SELECT count(*) FROM conversations").Scan(&count); err != nil || count != 0 {
		t.Fatalf("orphan conversations: %d %v", count, err)
	}
}
