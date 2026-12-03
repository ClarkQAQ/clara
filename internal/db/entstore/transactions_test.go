package entstore

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"clara/internal/db/ent"
)

func TestSQLiteWriteWaitsBeyondBusyTimeout(t *testing.T) {
	store, err := Initialize(t.Context(), Config{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	release := make(chan struct{})
	releaseWriter := sync.OnceFunc(func() { close(release) })
	var writers sync.WaitGroup
	t.Cleanup(func() {
		releaseWriter()
		writers.Wait()
	})
	entered := make(chan struct{})
	first := make(chan error, 1)
	writers.Go(func() {
		first <- store.Write(ctx, func(tx *ent.Tx) error {
			if err := tx.RequestSetting.UpdateOneID(1).SetDays(5).Exec(ctx); err != nil {
				return err
			}
			close(entered)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	})
	select {
	case <-entered:
	case err := <-first:
		t.Fatalf("first writer did not acquire its transaction: %v", err)
	}
	readCtx, stopReading := context.WithTimeout(ctx, time.Second)
	defer stopReading()
	if err := store.Read(readCtx, func(tx *ent.Tx) error {
		settings, err := tx.RequestSetting.Get(readCtx, 1)
		if err == nil && settings.Days != 30 {
			t.Errorf("read transaction observed an uncommitted write: %d", settings.Days)
		}
		return err
	}); err != nil {
		t.Fatalf("WAL read blocked behind a writer: %v", err)
	}
	if _, err := store.RequestSetting.Get(readCtx, 1); err != nil {
		t.Fatalf("direct read blocked behind a writer: %v", err)
	}
	started := make(chan struct{})
	second := make(chan error, 1)
	writers.Go(func() {
		close(started)
		second <- store.Write(ctx, func(tx *ent.Tx) error {
			settings, err := tx.RequestSetting.Get(ctx, 1)
			if err != nil {
				return err
			}
			if settings.Days != 5 {
				return errors.New("second transaction started before the first committed")
			}
			return tx.RequestSetting.UpdateOneID(1).SetDays(7).Exec(ctx)
		})
	})
	<-started
	timer := time.NewTimer(5500 * time.Millisecond)
	defer timer.Stop()
	select {
	case err := <-second:
		t.Fatalf("second writer stopped waiting before the first committed: %v", err)
	case <-timer.C:
	}
	releaseWriter()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatalf("serialized writer failed after the SQLite busy timeout elapsed: %v", err)
	}
	settings, err := store.RequestSetting.Get(ctx, 1)
	if err != nil || settings.Days != 7 {
		t.Fatalf("serialized writes lost their result: %+v, %v", settings, err)
	}
}

func TestSQLiteWaitingWriteCancellationAndRollback(t *testing.T) {
	store, err := Initialize(t.Context(), Config{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	release := make(chan struct{})
	releaseWriter := sync.OnceFunc(func() { close(release) })
	var writers sync.WaitGroup
	t.Cleanup(func() {
		releaseWriter()
		writers.Wait()
	})
	entered := make(chan struct{})
	rollback := errors.New("roll back held writer")
	first := make(chan error, 1)
	writers.Go(func() {
		first <- store.Write(ctx, func(tx *ent.Tx) error {
			if err := tx.RequestSetting.UpdateOneID(1).SetDays(99).Exec(ctx); err != nil {
				return err
			}
			close(entered)
			select {
			case <-release:
				return rollback
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	})
	select {
	case <-entered:
	case err := <-first:
		t.Fatalf("first writer did not acquire its transaction: %v", err)
	}
	waitCtx, cancelWaiting := context.WithCancel(ctx)
	defer cancelWaiting()
	started := make(chan struct{})
	called := make(chan struct{}, 1)
	waiting := make(chan error, 1)
	writers.Go(func() {
		close(started)
		waiting <- store.Write(waitCtx, func(*ent.Tx) error {
			called <- struct{}{}
			return nil
		})
	})
	<-started
	cancelWaiting()
	select {
	case err := <-waiting:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("waiting writer returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("waiting writer did not respond to cancellation")
	}
	select {
	case <-called:
		t.Fatal("canceled writer executed its callback")
	default:
	}
	releaseWriter()
	if err := <-first; !errors.Is(err, rollback) {
		t.Fatalf("held writer did not roll back: %v", err)
	}
	if err := store.Write(waitCtx, func(*ent.Tx) error {
		t.Error("already-canceled writer executed its callback")
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("already-canceled write returned %v", err)
	}
	if err := store.Write(ctx, func(tx *ent.Tx) error {
		settings, err := tx.RequestSetting.Get(ctx, 1)
		if err != nil {
			return err
		}
		if settings.Days != 30 {
			t.Errorf("rolled-back value persisted: %d", settings.Days)
		}
		return tx.RequestSetting.UpdateOneID(1).SetDays(7).Exec(ctx)
	}); err != nil {
		t.Fatalf("cancellation or rollback retained the writer gate: %v", err)
	}
}
