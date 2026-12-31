package blob

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/archivejob"
	"clara/ent/cloud/archiveobject"
	"clara/pkg/util/id"
	"clara/pkg/util/zipstream"
)

func (s *Store) ArchiveConflicts(ctx context.Context, actor, key, cursor string) ([]string, error) {
	job, err := s.Archive(ctx, actor, key)
	if err != nil {
		return nil, err
	}
	if job.State != "waiting" {
		return nil, ErrVersionConflict
	}
	db, err := sql.Open("sqlite", filepath.Join(s.archiveDir(job.ID), "index.db"))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "SELECT name FROM entries WHERE clash=1 AND name>? ORDER BY name LIMIT 51", cursor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

func (t *archiveTask) importArchive(ctx context.Context) error {
	job := t.job
	target, err := t.LibraryFolder(ctx, job.AccountID, job.Target)
	if err != nil {
		return err
	}
	if t.limits.ZipBytes > 0 && job.Bytes > t.limits.ZipBytes {
		return ErrZipSize
	}
	if job.Policy == "" {
		if err = t.scan(ctx, target); err != nil {
			return err
		}
	} else {
		t.count = job.Total
		if err := t.checkCount(); err != nil {
			return err
		}
		info, err := os.Stat(filepath.Join(t.dir, "expanded"))
		if err != nil {
			return err
		}
		if err = t.addSize(info.Size()); err != nil {
			return err
		}
		if _, err = t.index.ExecContext(ctx, "UPDATE entries SET data=initial WHERE initial IS NOT NULL"); err != nil {
			return err
		}
	}
	for {
		conflicts, err := t.plan(ctx, target)
		if err != nil {
			return err
		}
		if conflicts > 0 && job.Policy == "" {
			if _, err = t.index.ExecContext(ctx, "UPDATE entries SET initial=data"); err != nil {
				return err
			}
			return t.db.ArchiveJob.UpdateOneID(job.ID).Where(archivejob.StateEQ("running")).SetState("waiting").SetTotal(t.count).SetConflicts(conflicts).SetUpdatedAt(time.Now().UnixMilli()).Exec(ctx)
		}
		if err = t.stage(ctx); err != nil {
			return err
		}
		if err = t.publish(ctx, target); !errors.Is(err, errExtractionTaken) {
			return err
		}
	}
}

func (t *archiveTask) scan(ctx context.Context, target LibraryEntry) error {
	f, err := t.sourceZIP(ctx, target)
	if err != nil {
		return err
	}
	if t.job.Operation == "extract" {
		defer os.Remove(f.Name())
	}
	defer f.Close()
	if t.job.Operation != "extract" {
		if err = t.cacheZIP(ctx, f, t.job.Bytes); err != nil {
			return err
		}
	}
	db, err := t.index.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer db.Rollback()
	content, err := os.Create(filepath.Join(t.dir, "expanded"))
	if err != nil {
		return err
	}
	defer content.Close()
	var offset int64
	err = zipstream.Walk(ctx, f, t.job.Bytes, func(z *zip.File) error {
		name := strings.TrimSuffix(z.Name, "/")
		if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\x00") || (!z.Mode().IsRegular() && !z.Mode().IsDir()) {
			return fs.ErrInvalid
		}
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if err := putArchiveItem(ctx, db, parent, archiveItem{Dir: true, Mode: fs.ModeDir | 0755}, true); err != nil {
				return err
			}
		}
		item := archiveItem{Dir: z.FileInfo().IsDir(), Mode: z.Mode(), Offset: offset}
		var meta archiveMetadata
		if json.Unmarshal([]byte(z.Comment), &meta) == nil && meta.Version == 1 {
			item.Metadata = meta
		}
		if !item.Dir {
			if z.UncompressedSize64 > math.MaxInt64 {
				return ErrZipExpanded
			}
			src, err := z.Open()
			if err != nil {
				return err
			}
			limit := t.MaxUploadBytes()
			if t.limits.TreeBytes > 0 {
				limit = min(limit, int64(t.limits.TreeBytes)-offset)
			}
			var r io.Reader = contextReader{ctx, src}
			if limit < math.MaxInt64 {
				r = io.LimitReader(r, limit+1)
			}
			var dst io.Writer = content
			var prefix headerPrefix
			if strings.EqualFold(path.Ext(name), ".md") {
				dst = io.MultiWriter(content, &prefix)
			}
			n, copyErr := io.Copy(dst, r)
			if prefix.Len() > 0 {
				item.Header = documentHeader(prefix.Bytes())
				switch typ := readDocumentLabels(item.Header).Type; typ {
				case "page", "memory":
					item.MediaClass = typ
				}
			}
			if err = errors.Join(copyErr, src.Close()); err != nil {
				return err
			}
			if err = t.addSize(n); err != nil {
				return err
			}
			if n > limit {
				return &FileSizeError{Kind: "file", Limit: limit}
			}
			item.Size = n
			offset += n
		}
		t.count++
		if err := t.checkCount(); err != nil {
			return err
		}
		if err := putArchiveItem(ctx, db, name, item, false); err != nil {
			return err
		}
		return t.progress(ctx, t.count)
	})
	if err != nil {
		return err
	}
	if t.job.Operation == "extract" {
		if err := wrapArchive(ctx, db, t.job.Name); err != nil {
			return err
		}
	}
	if err := t.markSkills(ctx, db); err != nil {
		return err
	}
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM entries").Scan(&t.count); err != nil {
		return err
	}
	if err = t.checkCount(); err != nil {
		return err
	}
	if err = content.Sync(); err != nil {
		return err
	}
	return db.Commit()
}

// Infer skill folders from their actual manifests before planning conflicts.
func (t *archiveTask) markSkills(ctx context.Context, db *sql.Tx) error {
	explicit := t.job.Operation == "skill"
	if root, err := getArchiveItem(ctx, db, "SKILL.md"); explicit && err == nil {
		if root.Dir || !isSkillHeader(root.Header) {
			return fs.ErrInvalid
		}
		if err := wrapArchive(ctx, db, t.job.Name); err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	found := false
	err := eachArchiveItem(ctx, db, func(name string, item archiveItem) error {
		if item.Dir || path.Base(name) != "SKILL.md" || path.Dir(name) == "." || !isSkillHeader(item.Header) {
			return nil
		}
		parent := path.Dir(name)
		for dir := path.Dir(parent); dir != "."; dir = path.Dir(dir) {
			ancestor, err := getArchiveItem(ctx, db, dir)
			if err != nil {
				return err
			}
			if ancestor.MediaClass == "skill" {
				return nil
			}
		}
		folder, err := getArchiveItem(ctx, db, parent)
		if err != nil {
			return err
		}
		found = true
		folder.MediaClass = "skill"
		return updateArchiveItem(ctx, db, parent, folder)
	})
	if err != nil {
		return err
	}
	if explicit && !found {
		return fs.ErrInvalid
	}
	return nil
}

func (t *archiveTask) plan(ctx context.Context, target LibraryEntry) (int64, error) {
	db, err := t.index.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer db.Rollback()
	if _, err = db.ExecContext(ctx, "UPDATE entries SET actual=NULL"); err != nil {
		return 0, err
	}
	var conflicts int64
	err = eachArchiveItem(ctx, db, func(name string, item archiveItem) error {
		parent := archiveItem{Dir: true, Actual: target.Path, Merge: true}
		if path.Dir(name) != "." {
			var err error
			parent, err = getArchiveItem(ctx, db, path.Dir(name))
			if err != nil {
				return err
			}
			if !parent.Dir {
				return fs.ErrInvalid
			}
		}
		item.Skip = parent.Skip
		item.Managed = parent.Managed || parent.MediaClass == "skill"
		item.Actual = path.Join(parent.Actual, path.Base(name))
		if t.job.Operation == "extract" && path.Dir(name) == "." {
			actual, err := t.extractionPath(ctx, target, name)
			if err != nil {
				return err
			}
			item.Actual = actual
		} else if !item.Skip && !item.Managed && parent.Merge {
			scope, where := t.Scope(Space), item.Actual
			n, err := scope.findFile(ctx, t.db.Client, target.OwnerID, where)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			oldDigest := ""
			if n.digest != nil {
				oldDigest = *n.digest
			}
			if t.job.Policy != "" && (item.OldID != n.ID || item.OldKind != n.libraryKind || item.OldMetaRevision != n.MetaRevision || item.OldDigest != oldDigest || item.Modified != n.Modified.UnixMilli()) {
				return ErrZipChanged
			}
			item.OldID = n.ID
			item.OldKind = n.libraryKind
			item.OldMetaRevision = n.MetaRevision
			item.OldDigest = oldDigest
			item.Modified = n.Modified.UnixMilli()
			item.Merge = err == nil && n.libraryKind == "folder" && item.Dir && item.MediaClass == ""
			item.Clash = err == nil && !item.Merge
			if item.Clash {
				conflicts++
				if n.Mode.IsDir() {
					v, err := scope.archiveVersion(ctx, t.db.Client, target.OwnerID, n.Path)
					if err != nil {
						return err
					}
					if t.job.Policy != "" && v != item.TreeVersion {
						return ErrZipChanged
					}
					item.TreeVersion = v
				}
				switch t.job.Policy {
				case "skip":
					item.Skip = true
				case "rename":
					for i := 2; ; i++ {
						candidate := path.Join(parent.Actual, renamed(path.Base(name), i))
						var taken bool
						if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM entries WHERE name=? OR actual=?)", strings.TrimPrefix(candidate, strings.TrimSuffix(target.Path, "/")+"/"), candidate).Scan(&taken); err != nil {
							return err
						}
						if taken {
							continue
						}
						where := candidate
						if err := scope.checkMissing(ctx, t.db.Client, target.OwnerID, where); errors.Is(err, fs.ErrExist) {
							continue
						} else if err != nil {
							return err
						}
						item.Actual = candidate
						item.OldID = ""
						item.OldKind = ""
						item.OldMetaRevision = 0
						item.OldDigest = ""
						item.Clash = false
						break
					}
				}
			}
		}
		item.ID = id.New("libfile")
		if item.OldID != "" && (item.Skip || item.Merge || item.sameKind()) {
			item.ID = item.OldID
		}
		return updateArchiveItem(ctx, db, name, item)
	})
	if err != nil {
		return 0, err
	}
	return conflicts, db.Commit()
}

func (t *archiveTask) stage(ctx context.Context) error {
	content, err := os.Open(filepath.Join(t.dir, "expanded"))
	if err != nil {
		return err
	}
	defer content.Close()
	db, err := t.index.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer db.Rollback()
	var done int64
	err = eachArchiveItem(ctx, db, func(name string, item archiveItem) error {
		done++
		if err := t.progress(ctx, done); err != nil {
			return err
		}
		if item.Skip {
			return nil
		}
		if item.Dir {
			return nil
		}
		parent, _ := getArchiveItem(ctx, db, path.Dir(name))
		reader, err := normalizeOKFReader(item.Actual, io.NewSectionReader(content, item.Offset, item.Size))
		if err != nil {
			return err
		}
		staged, err := StageContent(ctx, reader, t.MaxUploadBytes())
		if err != nil {
			return err
		}
		defer staged.Close()
		if err = t.checkSize(staged.kind, staged.Size); err != nil {
			return err
		}
		if parent.MediaClass == "skill" && path.Base(name) == "SKILL.md" {
			if err = validateSkillSource(ctx, staged.source()); err != nil {
				return err
			}
		}
		item.Header, err = contentHeader(staged.source(), nil)
		if err != nil {
			return err
		}
		// Keep the original section length if a concurrent extraction forces a new name.
		item.Digest = staged.SHA512
		if err = t.pin(ctx, staged); err != nil {
			return err
		}
		return updateArchiveItem(ctx, db, name, item)
	})
	if err != nil {
		return err
	}
	return db.Commit()
}

// Reserve the digest before starting the object write. GC observes this
// reservation even when a different upload of the same content rolls back.
func (t *archiveTask) pin(ctx context.Context, staged *StagedContent) error {
	key := staged.SHA512
	source := staged.source()
	t.prepareImage(ctx, &source)
	err := t.db.Write(ctx, func(tx *ent.Tx) error {
		if err := t.db.LockInstallation(ctx, tx); err != nil {
			return err
		}
		if err := tx.ArchiveObject.Create().SetJobID(t.job.ID).SetDigest(key).OnConflictColumns(archiveobject.FieldJobID, archiveobject.FieldDigest).Ignore().Exec(ctx); err != nil {
			return err
		}
		return source.saveBlob(ctx, tx, time.Now().UnixMilli())
	})
	if err != nil {
		return err
	}
	if _, err = t.scanStoredContent(ctx, key, staged.Size, staged.crc); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	reader, err := staged.Open()
	if err != nil {
		return err
	}
	defer reader.Close()
	if err = t.backend.putStream(ctx, key, reader, staged.Size, staged.SHA256, staged.md5); err != nil {
		return err
	}
	_, err = t.scanStoredContent(ctx, key, staged.Size, staged.crc)
	return err
}
