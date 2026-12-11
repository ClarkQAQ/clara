package blob

import (
	"context"
	"io/fs"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/storagechange"
	"entgo.io/ent/dialect/sql"
)

const shareActivity = "share_activity"

func (s *Store) recordShareActivity(ctx context.Context, tx *ent.Tx, nodeID int64, publicID, recipient string) error {
	if err := tx.StorageChange.Create().SetAccountID(recipient).SetScope(shareActivity).SetOperation("share").
		SetNodeID(nodeID).SetPublicID(publicID).SetPath([]byte("/")).SetCreatedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
		return err
	}
	s.db.NotifyStorageAfterCommit(tx, recipient)
	return nil
}

func (s *Store) WatchShareActivity(ctx context.Context, actor string, after int64, validate func() error, deliver func(int64) error) error {
	if after < 0 {
		return fs.ErrInvalid
	}
	wake, stop := s.db.WatchStorage(actor)
	defer stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	first := true
	for {
		latest := int64(0)
		if err := s.db.Read(ctx, func(tx *ent.Tx) error {
			if err := activeStorageAccount(ctx, tx.Client(), actor); err != nil {
				return err
			}
			value, err := tx.StorageChange.Query().Where(storagechange.AccountIDEQ(actor), storagechange.ScopeEQ(shareActivity)).
				Order(ent.Desc(storagechange.FieldID)).FirstID(ctx)
			if ent.IsNotFound(err) {
				return nil
			}
			latest = value
			return err
		}); err != nil {
			return err
		}
		if first || latest != after {
			if err := deliver(latest); err != nil {
				return err
			}
			first, after = false, latest
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-tick.C:
		case <-heartbeat.C:
			if err := validate(); err != nil {
				return err
			}
		}
	}
}

type StorageChange struct {
	Sequence, MetaRevision                          int64
	NodeID, Path, PreviousPath, Operation, Revision string
}

type StorageChanges struct {
	Sequence int64
	Reset    bool
	Changes  []StorageChange
}

func (s *Store) WatchNode(ctx context.Context, actor, rawID string, after int64, validate func() error, deliver func(StorageChanges) error) error {
	if after < 0 {
		return fs.ErrInvalid
	}
	id, err := ResolveFileID(ctx, s.db.Client, rawID)
	if err != nil {
		return err
	}
	node, err := s.db.File.Get(ctx, id)
	if err != nil {
		return fileError(err)
	}
	wake, stop := s.db.WatchStorage(node.AccountID)
	defer stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	initial := after == 0
	for {
		changes, err := s.readNodeChanges(ctx, actor, id, after, initial)
		if err != nil {
			return err
		}
		if changes.Reset || len(changes.Changes) > 0 {
			if err := deliver(changes); err != nil {
				return err
			}
		}
		after = changes.Sequence
		initial = false
		if len(changes.Changes) == 100 {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-tick.C:
		case <-heartbeat.C:
			if err := validate(); err != nil {
				return err
			}
		}
	}
}

func (s *Store) readNodeChanges(ctx context.Context, actor string, id, after int64, initial bool) (StorageChanges, error) {
	page := StorageChanges{Sequence: after}
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		client := tx.Client()
		if err := activeStorageAccount(ctx, client, actor); err != nil {
			return err
		}
		node, err := loadShareNode(ctx, client, id, false)
		if err != nil {
			return err
		}
		var joinedAt, joinedSequence int64
		if node.AccountID != actor {
			access, err := resolveShare(ctx, client, actor, id, false)
			if err != nil {
				return err
			}
			joinedAt, joinedSequence = access.grant.JoinedAt, access.grant.JoinedSequence
		}
		root := string(node.Path)
		filterPrivate := Scope(node.Kind) == Space && node.AccountID != actor
		pathVisible := func(name string) bool {
			return underPath(name, root) && (!filterPrivate || FilePathShareable(name))
		}
		query := tx.StorageChange.Query().Where(storagechange.AccountIDEQ(node.AccountID), storagechange.ScopeEQ(node.Kind),
			storagechange.CreatedAtGTE(joinedAt), storagechange.IDGT(joinedSequence), func(selector *sql.Selector) {
				visible := func(column string) *sql.Predicate {
					within := sql.Or(sql.EQ(column, node.Path), pathRange(column, root+"/"))
					if filterPrivate {
						return sql.And(within, shareableFilePathCondition(column))
					}
					return within
				}
				selector.Where(sql.Or(visible(selector.C(storagechange.FieldPath)), visible(selector.C(storagechange.FieldPreviousPath)),
					sql.EQ(selector.C(storagechange.FieldNodeID), id)))
			})
		if initial {
			page.Reset = true
		} else if after != 0 {
			present, err := query.Clone().Where(storagechange.IDEQ(after)).Exist(ctx)
			if err != nil {
				return err
			}
			page.Reset = !present
		}
		if page.Reset {
			latest, err := query.Order(ent.Desc(storagechange.FieldID)).FirstID(ctx)
			if ent.IsNotFound(err) {
				page.Sequence = 0
				return nil
			}
			page.Sequence = latest
			return err
		}
		rows, err := query.Where(storagechange.IDGT(after)).Order(ent.Asc(storagechange.FieldID)).Limit(100).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			change := StorageChange{Sequence: row.ID, Operation: row.Operation, NodeID: row.PublicID}
			if !filterPrivate || pathVisible(string(row.Path)) {
				change.MetaRevision, change.Revision = row.MetaRevision, row.Revision
			}
			if pathVisible(string(row.Path)) {
				change.Path = viewPath("/", root, string(row.Path))
			}
			if len(row.PreviousPath) > 0 && pathVisible(string(row.PreviousPath)) {
				change.PreviousPath = viewPath("/", root, string(row.PreviousPath))
			}
			page.Changes = append(page.Changes, change)
			page.Sequence = row.ID
		}
		return nil
	})
	return page, err
}
