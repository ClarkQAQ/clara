package blob

import (
	"context"
	"io/fs"
	"slices"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/storagechange"
	"clara/ent/cloud/storagegrant"

	"entgo.io/ent/dialect/sql"
)

const shareActivity = "share_activity"

// A tree operation can change a directly shared descendant even when the
// root itself has no grants. One cursor advance per recipient is sufficient.
func (s *ScopedStore) recordSharedTreeActivity(ctx context.Context, tx *ent.Tx, entries []fileEntry) error {
	if s.kind != Space {
		return nil
	}
	notified := make(map[string]bool)
	for batch := range slices.Chunk(entries, fileBatchSize) {
		ids := make([]int64, len(batch))
		names := make(map[int64]string, len(batch))
		for i, entry := range batch {
			ids[i] = entry.id
			names[entry.id] = entry.ID
		}
		grants, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDIn(ids...), storagegrant.JoinedAtGT(0)).
			Select(storagegrant.FieldNodeID, storagegrant.FieldAccountID).All(ctx)
		if err != nil {
			return err
		}
		for _, grant := range grants {
			if notified[grant.AccountID] {
				continue
			}
			if err := s.recordShareActivity(ctx, tx, grant.NodeID, names[grant.NodeID], grant.AccountID); err != nil {
				return err
			}
			notified[grant.AccountID] = true
		}
	}
	return nil
}

func (s *ScopedStore) recordShareActivity(ctx context.Context, tx *ent.Tx, nodeID int64, publicID, recipient string) error {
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
		if err := waitForStorage(ctx, wake, heartbeat.C, validate); err != nil {
			return err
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
	wake, stop := s.db.WatchStorage(node.AccountID, actor)
	defer stop()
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
		if err := waitForStorage(ctx, wake, heartbeat.C, validate); err != nil {
			return err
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
		node, err := loadShareNode(ctx, client, id)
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
		pathVisible := func(name string) bool {
			return underPath(name, root)
		}
		query := tx.StorageChange.Query().Where(storagechange.AccountIDEQ(node.AccountID), storagechange.ScopeEQ(node.Namespace),
			storagechange.CreatedAtGTE(joinedAt), storagechange.IDGT(joinedSequence), func(selector *sql.Selector) {
				visible := func(column string) *sql.Predicate {
					return sql.Or(sql.EQ(column, node.Path), pathRange(column, root+"/"))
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
			if node.AccountID == actor || pathVisible(string(row.Path)) {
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

func waitForStorage(ctx context.Context, wake <-chan struct{}, heartbeat <-chan time.Time, validate func() error) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
			return nil
		case <-heartbeat:
			if err := validate(); err != nil {
				return err
			}
		}
	}
}
