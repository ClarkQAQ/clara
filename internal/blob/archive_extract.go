package blob

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	ent "clara/ent/cloud"
)

type archiveSource struct {
	ID, Revision string
}

func (e LibraryEntry) isZIP() bool {
	return e.Scope == Space && e.Kind == "archive" && strings.EqualFold(path.Ext(e.Name), ".zip")
}

// Resolve the same file in the authorized destination before reading and again at publication.
func (t *archiveTask) extractionContent(ctx context.Context, c *ent.Client, parent LibraryEntry) (DownloadContent, error) {
	entry, err := t.Scope(Space).findFile(ctx, c, parent.OwnerID, path.Join(parent.Path, t.job.Name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return DownloadContent{}, err
	}
	if entry.ID != t.source.ID || entry.digest == nil || *entry.digest != t.source.Revision {
		return DownloadContent{}, ErrZipChanged
	}
	return entry.downloadContent(), nil
}

func (t *archiveTask) openExtraction(ctx context.Context, target LibraryEntry) (io.ReadCloser, error) {
	raw, err := os.ReadFile(filepath.Join(t.dir, "source.json"))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &t.source); err != nil {
		return nil, err
	}
	content, err := t.extractionContent(ctx, t.db.Client, target)
	if err != nil {
		return nil, err
	}
	return t.OpenDownload(ctx, content)
}

// An implicit parent in the index counts as a directory even if the ZIP omitted its record.
func wrapArchive(ctx context.Context, db *sql.Tx, name string) error {
	base, err := LibraryName(strings.TrimSuffix(name, path.Ext(name)))
	if err != nil {
		return err
	}
	base = path.Base(base)
	var other bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM entries WHERE instr(name,'/')=0 AND name<>?)", base).Scan(&other); err != nil {
		return err
	}
	if !other {
		item, err := getArchiveItem(ctx, db, base)
		if err == nil && item.Dir {
			return nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	// Move through an unused prefix so an existing child cannot clash with a renamed entry.
	if _, err = db.ExecContext(ctx, "UPDATE entries SET name='/'||name"); err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, "UPDATE entries SET name=?||name", base); err != nil {
		return err
	}
	return putArchiveItem(ctx, db, base, archiveItem{Dir: true, Mode: fs.ModeDir | 0755}, false)
}

var errExtractionTaken = errors.New("extraction directory already exists")

func (t *archiveTask) extractionPath(ctx context.Context, parent LibraryEntry, name string) (string, error) {
	scope := t.Scope(Space)
	candidate := path.Join(parent.Path, name)
	for i := 2; ; i++ {
		err := scope.checkMissing(ctx, t.db.Client, parent.OwnerID, candidate)
		if !errors.Is(err, fs.ErrExist) {
			return candidate, err
		}
		candidate = path.Join(parent.Path, fmt.Sprintf("%s (%d)", name, i))
	}
}
