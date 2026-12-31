package blob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/archiveobject"
	"clara/internal/selected/billing/cloud"
)

func (a archiveItem) sameKind() bool {
	kind := a.MediaClass
	if kind == "" {
		if a.Dir {
			kind = "folder"
		} else {
			kind, _ = libraryMedia(a.Actual)
		}
	}
	return a.OldKind == kind
}

func (s *ScopedStore) archiveVersion(ctx context.Context, c *ent.Client, owner, name string) (string, error) {
	h := sha256.New()
	err := visitFilesByPath(ctx, s.nodes(c, owner).Where(pathTree(name)), func(e fileEntry) {
		fmt.Fprintf(h, "%q %q %d %d\n", e.Path, e.ID, e.Modified.UnixMilli(), e.MetaRevision)
		if e.digest != nil {
			io.WriteString(h, *e.digest)
		}
	})
	return hex.EncodeToString(h.Sum(nil)), err
}

func (t *archiveTask) publish(ctx context.Context, target LibraryEntry) error {
	owner := target.OwnerID
	return t.writeAccount(ctx, owner, true, func(tx *ent.Tx) error {
		folder, err := t.FolderTx(ctx, tx, t.job.AccountID, t.job.Target)
		if err != nil {
			return err
		}
		if folder.Path != target.Path || folder.OwnerID != owner {
			return ErrZipChanged
		}
		if t.job.Operation == "extract" {
			if _, err := t.extractionContent(ctx, tx.Client(), folder); err != nil {
				return err
			}
		}
		now := time.Now()
		before, err := storageUsage(ctx, tx.Client(), owner, now.UnixMilli())
		if err != nil {
			return err
		}
		scope := t.Scope(Space)
		scope.creatorID = t.job.AccountID
		scope.batchChanges = true
		err = eachArchiveItem(ctx, t.index, func(name string, a archiveItem) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if a.Skip {
				return nil
			}
			where := a.Actual
			e := fileEntry{Entry: Entry{Path: where, ID: a.ID, Mode: a.Mode, Modified: now, Meta: a.Metadata.Meta}, header: a.Header, restore: true}
			if !a.Dir {
				e.digest = &a.Digest
			}
			if !a.Managed {
				old, err := scope.findFile(ctx, tx.Client(), owner, where)
				if err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
				if t.job.Operation == "extract" && path.Dir(name) == "." && old.ID != "" {
					return errExtractionTaken
				}
				if old.ID != a.OldID || old.libraryKind != a.OldKind || old.MetaRevision != a.OldMetaRevision {
					return ErrZipChanged
				}
				if a.Merge {
					return nil
				}
				if old.ID != "" {
					if old.Modified.UnixMilli() != a.Modified || (old.digest != nil && *old.digest != a.OldDigest) {
						return ErrZipChanged
					}
					if old.Mode.IsDir() {
						v, err := scope.archiveVersion(ctx, tx.Client(), owner, where)
						if err != nil {
							return err
						}
						if v != a.TreeVersion {
							return ErrZipChanged
						}
					}
					if a.ID == old.ID {
						e.id, e.createdAt, e.MetaRevision = old.id, old.createdAt, old.MetaRevision+1
						e.creatorID = old.creatorID
					}
					if err := scope.deleteTree(ctx, tx, owner, where); err != nil {
						return err
					}
				}
			}
			if err := scope.createFiles(ctx, tx, owner, []fileEntry{e}); err != nil {
				return err
			}
			return nil
		})
		if err != nil {
			return err
		}
		if scope.changed {
			scope.notifyChanges(ctx, tx, owner, true)
		}
		after, err := storageUsage(ctx, tx.Client(), owner, now.UnixMilli())
		if err != nil {
			return err
		}
		if after > before {
			rights, err := billing.ResolveRights(ctx, tx.Client(), owner, now.UnixMilli())
			if err != nil {
				return err
			}
			if rights.StorageDisabled || rights.StorageBytes > 0 && after > rights.StorageBytes {
				return ErrQuota
			}
		}
		if _, err = tx.ArchiveObject.Delete().Where(archiveobject.JobIDEQ(t.job.ID)).Exec(ctx); err != nil {
			return err
		}
		return t.finish(tx.Client(), t.job.Bytes).Exec(ctx)
	})
}
