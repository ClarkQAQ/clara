package entstore

import (
	"context"
	"sync/atomic"

	"clara/internal/db/ent"
)

type committedChangesKey struct{}

// TrackCommittedChanges scopes mutation receipts to this execution.
func TrackCommittedChanges(ctx context.Context) (context.Context, *atomic.Bool) {
	changed := new(atomic.Bool)
	return context.WithValue(ctx, committedChangesKey{}, changed), changed
}

func TrackingCommittedChanges(ctx context.Context) bool {
	return committedChanges(ctx) != nil
}

func committedChanges(ctx context.Context) *atomic.Bool {
	changed, _ := ctx.Value(committedChangesKey{}).(*atomic.Bool)
	return changed
}

// MarkCommittedChange records an already successful change outside a database transaction.
func MarkCommittedChange(ctx context.Context) {
	if changed := committedChanges(ctx); changed != nil {
		changed.Store(true)
	}
}

// MarkChangeAfterCommit records a change only if the transaction commits.
func MarkChangeAfterCommit(ctx context.Context, tx *ent.Tx) {
	changed := committedChanges(ctx)
	if changed == nil || changed.Load() {
		return
	}
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			if err := next.Commit(ctx, tx); err != nil {
				return err
			}
			changed.Store(true)
			return nil
		})
	})
}
