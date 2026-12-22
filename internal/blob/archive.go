package blob

import (
	"archive/zip"
	ent "clara/ent/cloud"
	"clara/ent/cloud/archivejob"
	"clara/ent/cloud/file"
	"clara/internal/runtimesettings"
	store "clara/internal/store/cloud"
	"clara/internal/zipstream"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type archiveTask struct {
	*Store
	job             *ent.ArchiveJob
	source          archiveSource
	dir             string
	limits          runtimesettings.Limits
	index           *sql.DB
	count, expanded int64
	reported        time.Time
}

// Each ZIP central record carries its own part of the versioned manifest.
// Standard extractors ignore these comments and unpack the original files.
type archiveMetadata struct {
	Meta    map[string]any `json:"meta,omitempty"`
	Version int            `json:"clara,omitempty"`
}

type archiveItem struct {
	Offset             int64
	Managed            bool
	MediaClass         string
	OldMetaRevision    int64
	OldKind            string
	TreeVersion        string
	Metadata           archiveMetadata
	Dir                bool
	Size               int64
	CRC                uint32
	Digest, Header     string
	Mode               fs.FileMode
	Actual             string
	OldID, OldDigest   string
	Modified           int64
	Clash, Merge, Skip bool
	ID                 string
}

func (t *archiveTask) execute(ctx context.Context) error {
	ctx = store.WithoutDebugLogging(ctx)
	idx, err := sql.Open("sqlite", filepath.Join(t.dir, "index.db"))
	if err != nil {
		return err
	}
	defer idx.Close()
	idx.SetMaxOpenConns(1)
	t.index = idx
	if _, err = idx.ExecContext(ctx, "PRAGMA temp_store=FILE; PRAGMA journal_mode=DELETE; PRAGMA synchronous=NORMAL"); err != nil {
		return err
	}
	if t.job.Policy == "" {
		if _, err = idx.ExecContext(ctx, `DROP TABLE IF EXISTS entries;
 CREATE TABLE entries (name TEXT PRIMARY KEY, data BLOB NOT NULL, initial BLOB, clash INTEGER DEFAULT 0, actual TEXT, implicit INTEGER DEFAULT 0);
 CREATE INDEX destinations ON entries(actual);`); err != nil {
			return err
		}
	}
	if t.job.Operation == "export" {
		return t.export(ctx)
	}
	return t.importArchive(ctx)
}

func (t *archiveTask) progress(ctx context.Context, count int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if time.Since(t.reported) < 300*time.Millisecond {
		return nil
	}
	t.reported = time.Now()
	return t.db.ArchiveJob.UpdateOneID(t.job.ID).Where(archivejob.StateEQ("running")).SetProcessed(count).SetTotal(t.count).SetUpdatedAt(t.reported.UnixMilli()).Exec(ctx)
}

func (t *archiveTask) addSize(size int64) error {
	if size < 0 || size > math.MaxInt64-t.expanded {
		return ErrZipExpanded
	}
	t.expanded += size
	if t.limits.TreeBytes > 0 && t.expanded > int64(t.limits.TreeBytes) {
		return ErrZipExpanded
	}
	return nil
}

func (t *archiveTask) checkCount() error {
	if t.limits.TreeEntries > 0 && t.count > int64(t.limits.TreeEntries) {
		return ErrZipEntries
	}
	return nil
}

type archiveSQL interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func putArchiveItem(ctx context.Context, db archiveSQL, name string, item archiveItem, implicit bool) error {
	body, err := json.Marshal(item)
	if err != nil {
		return err
	}
	statement := "INSERT INTO entries(name,data,implicit) VALUES(?,?,?)"
	if implicit {
		statement += " ON CONFLICT(name) DO NOTHING"
	} else {
		statement += " ON CONFLICT(name) DO UPDATE SET data=excluded.data, implicit=0 WHERE entries.implicit=1"
	}
	r, err := db.ExecContext(ctx, statement, name, body, implicit)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); !implicit && n == 0 {
		return fs.ErrExist
	}
	return nil
}

func getArchiveItem(ctx context.Context, db archiveSQL, name string) (archiveItem, error) {
	var item archiveItem
	var body []byte
	err := db.QueryRowContext(ctx, "SELECT data FROM entries WHERE name=?", name).Scan(&body)
	if err == nil {
		err = json.Unmarshal(body, &item)
	}
	return item, err
}

func updateArchiveItem(ctx context.Context, db archiveSQL, name string, item archiveItem) error {
	data, err := json.Marshal(item)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "UPDATE entries SET data=?,clash=?,actual=? WHERE name=?", data, item.Clash, item.Actual, name)
	return err
}

func eachArchiveItem(ctx context.Context, db archiveSQL, visit func(string, archiveItem) error) error {
	var after string
	for {
		var name string
		var data []byte
		err := db.QueryRowContext(ctx, "SELECT name,data FROM entries WHERE name>? ORDER BY name LIMIT 1", after).Scan(&name, &data)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var item archiveItem
		if err = json.Unmarshal(data, &item); err != nil {
			return err
		}
		if err = visit(name, item); err != nil {
			return err
		}
		after = name
	}
}

func walkArchiveNodes(ctx context.Context, q *ent.FileQuery, yield func(*ent.File) error) error {
	q.WithBlob().Order(ent.Asc(file.FieldPath)).Limit(fileBatchSize)
	var after []byte
	for {
		page := q.Clone()
		if after != nil {
			page.Where(file.PathGT(after))
		}
		rows, err := page.All(ctx)
		if err != nil {
			return err
		}
		for _, n := range rows {
			if err := yield(n); err != nil {
				return err
			}
		}
		if len(rows) < fileBatchSize {
			return nil
		}
		after = rows[len(rows)-1].Path
	}
}

func (t *archiveTask) verifySources(ctx context.Context) error {
	rows, err := t.index.QueryContext(ctx, "SELECT id,location,version FROM roots WHERE version IS NOT NULL")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key, name, version string
		if err := rows.Scan(&key, &name, &version); err != nil {
			return err
		}
		root, err := t.LibraryEntry(ctx, t.job.AccountID, key)
		if err != nil {
			return err
		}
		if root.Path != name {
			return ErrZipChanged
		}
		current, err := t.Scope(root.Scope).archiveVersion(ctx, t.db.Client, root.OwnerID, name)
		if err != nil {
			return err
		}
		if current != version {
			return ErrZipChanged
		}
	}
	return rows.Err()
}

func (t *archiveTask) export(ctx context.Context) error {
	fileIDs, err := os.Open(filepath.Join(t.dir, "selection"))
	if err != nil {
		return err
	}
	defer fileIDs.Close()
	snapshot, err := t.index.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer snapshot.Rollback()
	if _, err = snapshot.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS roots(id TEXT PRIMARY KEY,owner TEXT,location TEXT,scope TEXT,version TEXT); DELETE FROM roots"); err != nil {
		return err
	}
	err = t.db.Read(ctx, func(tx *ent.Tx) error {
		for pass := 0; pass < 2; pass++ {
			if _, err := fileIDs.Seek(0, 0); err != nil {
				return err
			}
			dec := json.NewDecoder(fileIDs)
			for {
				var key string
				if err := dec.Decode(&key); err == io.EOF {
					break
				} else if err != nil {
					return err
				}
				root, err := t.LibraryEntryTx(ctx, tx, t.job.AccountID, key)
				if err != nil {
					return err
				}
				if pass == 0 {
					if _, err = snapshot.ExecContext(ctx, "INSERT OR IGNORE INTO roots VALUES(?,?,?,?,NULL)", key, root.OwnerID, root.Path, string(root.Scope)); err != nil {
						return err
					}
					continue
				}
				var covered bool
				if err = snapshot.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM roots WHERE owner=? AND id<>? AND scope=? AND substr(?,1,length(location)+1)=location||'/') OR EXISTS(SELECT 1 FROM roots WHERE id=? AND version IS NOT NULL)", root.OwnerID, key, string(root.Scope), root.Path, key).Scan(&covered); err != nil {
					return err
				}
				if covered {
					continue
				}
				base := path.Base(root.Path)
				for i := 2; ; i++ {
					if _, err = getArchiveItem(ctx, snapshot, base); errors.Is(err, sql.ErrNoRows) {
						break
					} else if err != nil {
						return err
					}
					base = renamed(path.Base(root.Path), i)
				}
				scope := t.Scope(root.Scope)
				version, err := scope.archiveVersion(ctx, tx.Client(), root.OwnerID, root.Path)
				if err != nil {
					return err
				}
				if _, err = snapshot.ExecContext(ctx, "UPDATE roots SET version=? WHERE id=?", version, key); err != nil {
					return err
				}
				save := func(name string, n *ent.File) error {
					e := nodeEntry(n)
					item := archiveItem{Dir: e.Mode.IsDir(), Size: e.Size, Mode: e.Mode, Modified: n.ModifiedAt, CRC: e.checksum}
					if e.digest != nil {
						item.Digest = *e.digest
					}
					if len(e.Meta) > 0 {
						item.Metadata.Meta = e.Meta
						item.Metadata.Version = 1
					}
					if err := t.addSize(item.Size); err != nil {
						return err
					}
					t.count++
					if err := t.checkCount(); err != nil {
						return err
					}
					return putArchiveItem(ctx, snapshot, name, item, false)
				}
				q := scope.nodes(tx.Client(), root.OwnerID).Where(pathTree(root.Path))
				err = walkArchiveNodes(ctx, q, func(n *ent.File) error {
					name := base + strings.TrimPrefix(string(n.Path), root.Path)
					return save(name, n)
				})
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err = snapshot.Commit(); err != nil {
		return err
	}
	out, err := os.Create(filepath.Join(t.dir, "output.zip"))
	if err != nil {
		return err
	}
	defer out.Close()
	directory, err := os.Create(filepath.Join(t.dir, "central"))
	if err != nil {
		return err
	}
	defer directory.Close()
	writer := zipstream.NewWriter(out, directory)
	var processed int64
	err = eachArchiveItem(ctx, t.index, func(name string, item archiveItem) error {
		h := zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.UnixMilli(item.Modified)}
		h.SetMode(item.Mode)
		if item.Metadata.Version != 0 {
			meta, err := json.Marshal(item.Metadata)
			if err != nil {
				return err
			}
			h.Comment = string(meta)
		}
		if item.Dir {
			h.Name += "/"
			if err := writer.Add(h, nil); err != nil {
				return err
			}
		} else {
			src, err := t.openVerified(ctx, item.Digest, item.Size, item.CRC)
			if err != nil {
				return err
			}
			if err = errors.Join(writer.Add(h, contextReader{ctx, src}), src.Close()); err != nil {
				return err
			}
		}
		if t.limits.ZipBytes > 0 && writer.Size() > t.limits.ZipBytes {
			return ErrZipSize
		}
		processed++
		return t.progress(ctx, processed)
	})
	if err != nil {
		return err
	}
	if err = writer.Close(); err != nil {
		return err
	}
	if t.limits.ZipBytes > 0 && writer.Size() > t.limits.ZipBytes {
		return ErrZipSize
	}
	if err = out.Sync(); err != nil {
		return err
	}
	if err = t.cacheZIP(ctx, out, writer.Size()); err != nil {
		return err
	}
	if err = t.verifySources(ctx); err != nil {
		return err
	}
	return t.finish(t.db.Client, writer.Size()).Exec(ctx)
}

func (t *archiveTask) finish(c *ent.Client, size int64) *ent.ArchiveJobUpdateOne {
	now := time.Now()
	return c.ArchiveJob.UpdateOneID(t.job.ID).Where(archivejob.StateEQ("running")).SetState("done").SetBytes(size).SetProcessed(t.count).SetTotal(t.count).SetUpdatedAt(now.UnixMilli()).SetExpiresAt(now.Add(t.archiveTTL()).UnixMilli())
}

func renamed(name string, n int) string {
	ext := path.Ext(name)
	return fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), n, ext)
}
