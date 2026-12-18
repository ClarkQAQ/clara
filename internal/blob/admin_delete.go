package blob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"clara/internal/audit"
	"clara/internal/db/ent"
	storedblob "clara/internal/db/ent/blob"
	"clara/internal/db/ent/conversation"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/librarybookmark"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/specialfile"
	"clara/internal/db/ent/storagegrant"
	"clara/internal/db/ent/trashfile"
	"clara/internal/db/ent/trashitem"
	"clara/internal/db/ent/wikiattachment"
	"clara/internal/db/ent/wikipage"
	"entgo.io/ent/dialect/sql"
)

var ErrDeletionChanged = errors.New("blob deletion impact changed")

type DeletionImpact struct {
	Revision                                                                          string
	Objects, Bytes, Accounts, References, AdditionalFiles, Pages, SpaceResets, Skills int64
}

type DeletionResult struct {
	Failed, Reused []string
}

type deletionPlan struct {
	DeletionImpact
	keys  []string
	files map[int64]*ent.File
	trash map[int64]*ent.TrashFile
}

func (s *Store) PreviewDeletion(ctx context.Context, digests []string) (DeletionImpact, error) {
	var impact DeletionImpact
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		plan, err := planDeletion(ctx, tx, digests)
		if err == nil {
			impact = plan.DeletionImpact
		}
		return err
	})
	return impact, err
}

func wikiDocument(name string) (space, page, attachment string) {
	parts := strings.Split(strings.TrimPrefix(name, "/"), "/")
	switch {
	case len(parts) == 2 && parts[1] == "space.md":
		return parts[0], "", ""
	case len(parts) == 4 && parts[1] == "pages" && parts[3] == "page.md":
		return parts[0], parts[2], ""
	case len(parts) == 5 && parts[1] == "pages" && parts[3] == "attachments":
		return parts[0], parts[2], parts[4]
	}
	return "", "", ""
}

func planDeletion(ctx context.Context, tx *ent.Tx, digests []string) (*deletionPlan, error) {
	if len(digests) == 0 {
		return nil, fs.ErrInvalid
	}
	keys := slices.Clone(digests)
	slices.Sort(keys)
	keys = slices.Compact(keys)
	for _, key := range keys {
		if _, err := contentDigest(key); err != nil {
			return nil, fs.ErrInvalid
		}
	}
	p := &deletionPlan{keys: keys, files: make(map[int64]*ent.File), trash: make(map[int64]*ent.TrashFile)}
	p.Objects = int64(len(keys))
	owners := map[string]bool{}
	var trees []predicate.File
	var recycled []predicate.TrashFile
	live := tx.File.Query().Select(file.FieldID, file.FieldPublicID, file.FieldAccountID, file.FieldKind,
		file.FieldPath, file.FieldDigest, file.FieldLibraryHidden, file.FieldMetaRevision)
	binned := tx.TrashFile.Query().WithItem(func(q *ent.TrashItemQuery) {
		q.Select(trashitem.FieldID, trashitem.FieldAccountID)
	}).Select(trashfile.FieldID, trashfile.FieldPublicID, trashfile.FieldNodeID, trashfile.FieldItemID,
		trashfile.FieldKind, trashfile.FieldPath, trashfile.FieldDigest)
	hash := sha256.New()
	for batch := range slices.Chunk(keys, fileBatchSize) {
		objects, err := tx.Blob.Query().Where(storedblob.IDIn(batch...)).Order(ent.Asc(storedblob.FieldID)).All(ctx)
		if err != nil {
			return nil, err
		}
		if len(objects) != len(batch) {
			return nil, fs.ErrNotExist
		}
		for _, obj := range objects {
			fmt.Fprintf(hash, "object %s %d\n", obj.ID, obj.CreatedAt)
			p.Bytes += obj.Size
		}
		files, err := live.Clone().Where(file.DigestIn(batch...)).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			owners[f.AccountID] = true
			p.files[f.ID] = f
			name := string(f.Path)
			switch Scope(f.Kind) {
			case SkillPacks:
				if !packSkillManifest(name) {
					continue
				}
				p.Skills++
			case Knowledge:
				space, page, asset := wikiDocument(name)
				if space == "" || asset != "" {
					continue
				}
				if page == "" {
					p.SpaceResets++
					continue
				}
				p.Pages++
			default:
				continue
			}
			trees = append(trees, file.And(file.AccountIDEQ(f.AccountID), file.KindEQ(f.Kind), pathTree(path.Dir(name))))
		}
		special, err := tx.SpecialFile.Query().Where(specialfile.DigestIn(batch...)).Order(ent.Asc(specialfile.FieldID)).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, f := range special {
			owners[f.AccountID] = true
			fmt.Fprintf(hash, "special %d %q %q %q %s\n", f.ID, f.AccountID, f.Kind, f.Path, *f.Digest)
		}
		p.References += int64(len(special))
		trash, err := binned.Clone().Where(trashfile.DigestIn(batch...)).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, f := range trash {
			owners[f.Edges.Item.AccountID] = true
			p.trash[f.ID] = f
			if Scope(f.Kind) == SkillPacks && packSkillManifest(string(f.Path)) {
				p.Skills++
				recycled = append(recycled, trashfile.And(trashfile.ItemIDEQ(f.ItemID), trashfile.KindEQ(f.Kind), pathTree(path.Dir(string(f.Path)))))
			}
		}
	}
	p.Accounts = int64(len(owners))
	p.References += int64(len(p.files) + len(p.trash))
	// A page or skill and its members may all be selected in the same request.
	for batch := range slices.Chunk(trees, fileBatchSize) {
		rows, err := live.Clone().Where(file.Or(batch...)).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, f := range rows {
			if p.files[f.ID] == nil && f.Digest != nil {
				p.AdditionalFiles++
			}
			p.files[f.ID] = f
		}
	}
	for batch := range slices.Chunk(recycled, fileBatchSize) {
		rows, err := binned.Clone().Where(trashfile.Or(batch...)).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, f := range rows {
			if p.trash[f.ID] == nil && f.Digest != nil {
				p.AdditionalFiles++
			}
			p.trash[f.ID] = f
		}
	}
	for _, id := range slices.Sorted(maps.Keys(p.files)) {
		f := p.files[id]
		fmt.Fprintf(hash, "file %d %q %q %q %s\n", id, f.AccountID, f.Kind, f.Path, objectKey(f.Digest))
	}
	for _, id := range slices.Sorted(maps.Keys(p.trash)) {
		f := p.trash[id]
		fmt.Fprintf(hash, "trash %d %q %q %q %q %s\n", id, f.Edges.Item.AccountID, f.ItemID, f.Kind, f.Path, objectKey(f.Digest))
	}
	p.Revision = hex.EncodeToString(hash.Sum(nil))
	return p, nil
}

func objectKey(key *string) string {
	if key == nil {
		return ""
	}
	return *key
}

// Lock owners in the same order as cross-account file operations. Re-read the
// impact after acquiring the locks because a file may have moved to trash.
func (s *Store) lockHolders(ctx context.Context, tx *ent.Tx, keys []string) error {
	owners := map[string]bool{}
	for batch := range slices.Chunk(keys, fileBatchSize) {
		var ids []string
		err := tx.Blob.Query().Modify(func(sel *sql.Selector) {
			sel.From(referenceRows(sel.Dialect(), batch)).SelectDistinct("account_id")
		}).Scan(ctx, &ids)
		if err != nil {
			return err
		}
		for _, id := range ids {
			owners[id] = true
		}
	}
	for _, id := range slices.Sorted(maps.Keys(owners)) {
		if _, err := s.db.LockAccount(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

type ResetSpaceDocument func(context.Context, *ent.Tx, *KnowledgeWriter, string, []string) error

func (s *Store) DeleteObjects(ctx context.Context, actor audit.Actor, keys []string, revision string, confirmed bool, reset ResetSpaceDocument) (DeletionResult, error) {
	var uploads []string
	var result DeletionResult
	err := s.db.Write(ctx, func(tx *ent.Tx) error {
		if err := s.db.LockInstallation(ctx, tx); err != nil {
			return err
		}
		if err := s.lockHolders(ctx, tx, keys); err != nil {
			return err
		}
		p, err := planDeletion(ctx, tx, keys)
		if err != nil {
			return err
		}
		if p.Revision != revision || p.References > 0 && !confirmed {
			return ErrDeletionChanged
		}
		keys = p.keys
		if err := s.removeReferences(ctx, tx, p, actor, &uploads, reset); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "blob.delete", "blobs", nil, nil, struct {
			Digests []string
			DeletionImpact
		}{keys, p.DeletionImpact})
	})
	if err != nil {
		return result, s.cleanupFailedUploads(ctx, err, uploads)
	}
	// Never remove backing data until the reference changes have committed.
	for _, key := range keys {
		s.mu.Lock()
		removed, err := s.collectObject(ctx, key, unreferencedObject())
		s.mu.Unlock()
		if err != nil {
			result.Failed = append(result.Failed, key)
		} else if !removed {
			exists, err := s.db.Blob.Query().Where(storedblob.IDEQ(key)).Exist(ctx)
			if err != nil {
				result.Failed = append(result.Failed, key)
			} else if exists {
				result.Reused = append(result.Reused, key)
			}
		}
	}
	return result, nil
}

func (s *Store) removeReferences(ctx context.Context, tx *ent.Tx, p *deletionPlan, actor audit.Actor, uploads *[]string, reset ResetSpaceDocument) error {
	nodes := map[int64]string{}
	released := map[string]bool{}
	var ids []int64
	// Pack history attributes administrative changes to the acting administrator.
	ctx = context.WithValue(ctx, shareWriteKey{}, shareWriteCheck{actor: actor.Identity})
	for _, id := range slices.Sorted(maps.Keys(p.files)) {
		f := p.files[id]
		kind := Scope(f.Kind)
		if kind == Knowledge {
			spaceID, pageID, assetID := wikiDocument(string(f.Path))
			switch {
			case assetID != "":
				if _, err := tx.WikiAttachment.Delete().Where(wikiattachment.IDEQ(assetID), wikiattachment.PageIDEQ(pageID)).Exec(ctx); err != nil {
					return err
				}
			case pageID != "":
				if _, err := tx.WikiPage.Delete().Where(wikipage.IDEQ(pageID), wikipage.SpaceIDEQ(spaceID)).Exec(ctx); err != nil {
					return err
				}
			case spaceID != "":
				writer := &KnowledgeWriter{store: s.Scope(Knowledge), ctx: ctx, tx: tx, account: f.AccountID, uploads: uploads}
				if err := reset(ctx, tx, writer, spaceID, p.keys); err != nil {
					return err
				}
				continue
			}
		}
		if err := s.Scope(kind).recordChange(ctx, tx, f.AccountID, "remove", f, "", true); err != nil {
			return err
		}
		if kind == Space && utf8.Valid(f.Path) {
			if _, err := tx.Conversation.Update().Where(conversation.AccountIDEQ(f.AccountID), conversation.AvatarPathEQ(string(f.Path))).SetAvatarPath("").Save(ctx); err != nil {
				return err
			}
		}
		ids = append(ids, id)
		nodes[id] = f.PublicID
		if f.Digest != nil {
			released[*f.Digest] = true
		}
	}
	for batch := range slices.Chunk(ids, fileBatchSize) {
		if _, err := tx.File.Delete().Where(file.IDIn(batch...)).Exec(ctx); err != nil {
			return err
		}
	}
	for batch := range slices.Chunk(p.keys, fileBatchSize) {
		if _, err := tx.SpecialFile.Delete().Where(specialfile.DigestIn(batch...)).Exec(ctx); err != nil {
			return err
		}
	}
	items := map[string]bool{}
	for _, f := range p.trash {
		items[f.ItemID] = true
		if f.NodeID > 0 {
			nodes[f.NodeID] = f.PublicID
		}
		if f.Digest != nil {
			released[*f.Digest] = true
		}
	}
	for batch := range slices.Chunk(slices.Sorted(maps.Keys(p.trash)), fileBatchSize) {
		if _, err := tx.TrashFile.Delete().Where(trashfile.IDIn(batch...)).Exec(ctx); err != nil {
			return err
		}
	}
	for item := range items {
		q := tx.TrashFile.Query().Where(trashfile.ItemIDEQ(item))
		left, err := q.Clone().Exist(ctx)
		if err != nil {
			return err
		}
		if !left {
			if err := tx.TrashItem.DeleteOneID(item).Exec(ctx); err != nil {
				return err
			}
			continue
		}
		var total []int64
		if err := q.Modify(sumBlobSizes).Scan(ctx, &total); err != nil {
			return err
		}
		if err := tx.TrashItem.UpdateOneID(item).SetSize(total[0]).Exec(ctx); err != nil {
			return err
		}
	}
	nodeIDs := slices.Sorted(maps.Keys(nodes))
	for batch := range slices.Chunk(nodeIDs, fileBatchSize) {
		grants, err := tx.StorageGrant.Query().Where(storagegrant.NodeIDIn(batch...)).All(ctx)
		if err != nil {
			return err
		}
		for _, grant := range grants {
			if err := s.recordShareActivity(ctx, tx, grant.NodeID, nodes[grant.NodeID], grant.AccountID); err != nil {
				return err
			}
		}
		if _, err := tx.LibraryBookmark.Delete().Where(librarybookmark.NodeIDIn(batch...)).Exec(ctx); err != nil {
			return err
		}
	}
	if err := purgeNodeLinks(ctx, tx, nodeIDs); err != nil {
		return err
	}
	if err := s.Scope(Index).releaseBlobs(ctx, tx, slices.Sorted(maps.Keys(released)), time.Now().UnixMilli()); err != nil {
		return err
	}
	for batch := range slices.Chunk(p.keys, fileBatchSize) {
		remaining, err := tx.Blob.Query().Where(storedblob.IDIn(batch...), storedblob.Not(unreferencedObject())).Exist(ctx)
		if err != nil {
			return err
		}
		if remaining {
			return ErrDeletionChanged
		}
	}
	return nil
}
