package blob

import (
	"bufio"
	ent "clara/ent/cloud"
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func LibraryName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || len(name) > 255 || !utf8.ValidString(name) ||
		strings.ContainsAny(name, `/\:`) || strings.ContainsFunc(name, unicode.IsControl) {
		return "", fs.ErrInvalid
	}
	return "/" + name, nil
}

func skillManifestPath(name string) bool { return path.Base(name) == "SKILL.md" }

func ValidateSkillManifest(ctx context.Context, reader io.Reader) error {
	input := bufio.NewReader(reader)
	nonempty := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		value, size, err := input.ReadRune()
		if errors.Is(err, io.EOF) {
			if nonempty {
				return nil
			}
			return fs.ErrInvalid
		}
		if err != nil {
			return err
		}
		if value == 0 || value == utf8.RuneError && size == 1 {
			return fs.ErrInvalid
		}
		nonempty = nonempty || !unicode.IsSpace(value)
	}
}

func validateSkillSource(ctx context.Context, source contentSource) error {
	reader, err := source.open()
	if err != nil {
		return err
	}
	return errors.Join(ValidateSkillManifest(ctx, reader), reader.Close())
}

func (s *Store) FolderTx(ctx context.Context, tx *ent.Tx, actor, id string) (LibraryEntry, error) {
	if id == "" || id == "root" {
		return LibraryEntry{ID: "root", Path: "/", OwnerID: actor, Role: "owner", Kind: "folder", Scope: Space}, nil
	}
	item, err := s.LibraryEntryTx(ctx, tx, actor, id)
	if err != nil {
		return item, err
	}
	if item.Scope != Space || item.Kind != "folder" || item.Role == "viewer" {
		return item, fs.ErrPermission
	}
	return item, nil
}

func (w *KnowledgeWriter) createFolder(parent LibraryEntry, name, publicID string) (Entry, error) {
	if parent.OwnerID != w.account || parent.Kind != "folder" || parent.Role == "viewer" {
		return Entry{}, fs.ErrPermission
	}
	base, err := LibraryName(name)
	if err != nil {
		return Entry{}, err
	}
	target := path.Join(parent.Path, base)
	if err := w.store.checkMissing(w.ctx, w.tx.Client(), w.account, target); err != nil {
		return Entry{}, err
	}
	e := fileEntry{Entry: Entry{ID: publicID, Path: target, Mode: fs.ModeDir | 0755, Modified: time.Now()}, restore: publicID != ""}
	if err := w.store.createFiles(w.ctx, w.tx, w.account, []fileEntry{e}); err != nil {
		return Entry{}, err
	}
	return w.Stat(target)
}

func (s *Store) createLibraryFolder(ctx context.Context, actor, parentID, name, publicID string, manifest []byte) (LibraryEntry, error) {
	parent, err := s.LibraryFolder(ctx, actor, parentID)
	if err != nil {
		return LibraryEntry{}, err
	}
	var result LibraryEntry
	err = s.WriteKnowledge(ctx, actor, parent.OwnerID, func(tx *ent.Tx, w *KnowledgeWriter) error {
		folder, err := s.FolderTx(ctx, tx, actor, parentID)
		if err != nil {
			return err
		}
		if publicID != "" {
			item, _, current, err := s.skillSnapshot(ctx, tx, actor, publicID)
			if err == nil {
				if item.OwnerID != folder.OwnerID || item.Path != path.Join(folder.Path, name) || current != string(manifest) {
					return ErrVersionConflict
				}
				result = item
				return nil
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		entry, err := w.createFolder(folder, name, publicID)
		if err != nil {
			return err
		}
		if manifest != nil {
			if err := w.Write(path.Join(entry.Path, "SKILL.md"), manifest); err != nil {
				return err
			}
		}
		result, err = s.LibraryEntryTx(ctx, tx, actor, entry.ID)
		return err
	})
	return result, err
}
