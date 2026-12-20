package blob

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"path"
	"strings"
	"time"

	"clara/internal/db/ent"
)

type SkillMember struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Directory bool   `json:"directory"`
}
type LibrarySkill struct {
	Revision    string        `json:"revision"`
	Files       []SkillMember `json:"files"`
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Body        string        `json:"body"`
}
type SkillFileChange struct {
	Path      string  `json:"path"`
	To        string  `json:"to"`
	Remove    bool    `json:"remove"`
	Directory bool    `json:"directory"`
	Text      *string `json:"text"`
	Data      *[]byte `json:"data"`
}
type SkillEdit struct {
	Revision    string            `json:"revision"`
	Changes     []SkillFileChange `json:"changes"`
	Name        *string           `json:"name"`
	Description *string           `json:"description"`
	Body        *string           `json:"body"`
}

func skillManifest(raw string, edit SkillEdit) ([]byte, error) {
	document, fields := mapFrontmatter(raw, len(raw))
	changed := false
	for key, value := range map[string]*string{"name": edit.Name, "description": edit.Description} {
		if value != nil && fields[key] != *value {
			fields[key] = *value
			changed = true
		}
	}
	if edit.Body != nil {
		document.body = *edit.Body
	}
	if changed {
		var err error
		document.header, err = encodeFrontmatter(document.delimiter, fields)
		if err != nil {
			return nil, err
		}
	}
	return []byte(document.header + document.body), nil
}

func (s *Store) skillSnapshot(ctx context.Context, tx *ent.Tx, actor, id string) (LibraryEntry, LibrarySkill, string, error) {
	item, err := s.LibraryEntryTx(ctx, tx, actor, id)
	out := LibrarySkill{Files: []SkillMember{}}
	if err != nil {
		return item, out, "", err
	}
	if item.Kind != "skill" {
		return item, out, "", fs.ErrInvalid
	}
	rows, err := s.Scope(SkillPacks).readTreeEntries(ctx, tx.Client(), item.OwnerID, item.Path, -1)
	if err != nil {
		return item, out, "", err
	}
	out.Revision = versionFor(rows)
	var manifest string
	for _, r := range rows {
		if r.Path == "/" {
			continue
		}
		out.Files = append(out.Files, SkillMember{strings.TrimPrefix(r.Path, "/"), r.size, r.Mode.IsDir()})
		if r.Path == "/SKILL.md" && r.digest != nil {
			body, err := s.readVerified(ctx, *r.digest, r.size, r.checksum)
			if err != nil {
				return item, out, "", err
			}
			manifest = string(body)
		}
	}
	document, fields := mapFrontmatter(manifest, len(manifest))
	out.Body = document.body
	out.Name, _ = fields["name"].(string)
	out.Description, _ = fields["description"].(string)
	return item, out, manifest, nil
}
func (s *Store) GetLibrarySkill(ctx context.Context, actor, id string) (LibrarySkill, error) {
	var res LibrarySkill
	s.mu.RLock()
	defer s.mu.RUnlock()
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		var err error
		_, res, _, err = s.skillSnapshot(ctx, tx, actor, id)
		return err
	})
	return res, err
}
func skillMemberPath(root, name string) (string, error) {
	if !fs.ValidPath(name) || name == "." || strings.Contains(name, "\\") {
		return "", fs.ErrInvalid
	}
	return Clean(path.Join(root, name))
}
func (s *Store) SkillMemberContent(ctx context.Context, actor, id, name string) (DownloadContent, error) {
	item, err := s.LibraryEntry(ctx, actor, id)
	if err != nil {
		return DownloadContent{}, err
	}
	if item.Kind != "skill" {
		return DownloadContent{}, fs.ErrInvalid
	}
	rel, err := skillMemberPath(item.RelativePath, name)
	if err != nil {
		return DownloadContent{}, err
	}
	return s.PackDownloadMetadata(ctx, actor, item.PackID, rel)
}
func (s *Store) CreateLibrarySkill(ctx context.Context, actor, id, name string) (LibraryEntry, error) {
	root, err := packName(name)
	if err != nil {
		return LibraryEntry{}, err
	}
	manifest, err := skillManifest("", SkillEdit{Name: &name})
	if err != nil {
		return LibraryEntry{}, err
	}
	err = s.ReplacePackTrees(ctx, actor, id, []TreeUpdate{{Root: root, Files: []TreeFile{{Path: "/SKILL.md", Mode: 0644, Body: manifest}}}})
	if err != nil {
		return LibraryEntry{}, err
	}
	return s.LocateLibraryEntry(ctx, actor, LibraryLocator{PackID: id, RelativePath: root})
}
func (s *Store) SaveLibrarySkill(ctx context.Context, actor, id string, edit SkillEdit) (LibrarySkill, error) {
	item, err := s.LibraryEntry(ctx, actor, id)
	if err != nil {
		return LibrarySkill{}, err
	}
	if edit.Revision == "" {
		return LibrarySkill{}, ErrVersionConflict
	}
	store := s.Scope(SkillPacks)
	ctx = capturePackHistory(ctx, SkillPacks, "edit")
	err = s.writeUploads(ctx, item.OwnerID, func(tx *ent.Tx, uploads *[]string) error {
		item, current, manifest, err := s.skillSnapshot(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		if item.Role != "owner" && item.Role != "editor" {
			return fs.ErrPermission
		}
		if current.Revision != edit.Revision {
			return ErrVersionConflict
		}
		for _, change := range edit.Changes {
			target, err := skillMemberPath(item.Path, change.Path)
			if err != nil {
				return err
			}
			if target == path.Join(item.Path, "SKILL.md") && (change.Remove || change.Directory || change.To != "") {
				return fs.ErrInvalid
			}
			switch {
			case change.To != "":
				to, err := skillMemberPath(item.Path, change.To)
				if err != nil {
					return err
				}
				if underPath(to, target) {
					return fs.ErrInvalid
				}
				if err := store.checkMissing(ctx, tx.Client(), item.OwnerID, to); err != nil {
					return err
				}
				if err := store.isDirectory(ctx, tx.Client(), item.OwnerID, path.Dir(to)); err != nil {
					return err
				}
				if _, err := store.stat(ctx, tx.Client(), item.OwnerID, target); err != nil {
					return err
				}
				if err := store.renameTree(ctx, tx, item.OwnerID, target, to); err != nil {
					return err
				}
			case change.Remove:
				entry, err := store.stat(ctx, tx.Client(), item.OwnerID, target)
				if err != nil {
					return err
				}
				if err := store.removeTree(ctx, tx, item.OwnerID, entry); err != nil {
					return err
				}
			case change.Directory:
				if err := store.kind.validatePackPath(target, true); err != nil {
					return err
				}
				if err := store.makeDirs(ctx, tx, item.OwnerID, target, 0755); err != nil {
					return err
				}
			default:
				var data []byte
				switch {
				case change.Text != nil:
					data = []byte(*change.Text)
				case change.Data != nil:
					data = *change.Data
				default:
					return fs.ErrInvalid
				}
				if change.Path == "SKILL.md" {
					manifest = string(data)
				}
				if err := store.writeSkillMember(ctx, tx, uploads, item.OwnerID, target, data); err != nil {
					return err
				}
			}
		}
		if edit.Name != nil || edit.Description != nil || edit.Body != nil {
			data, err := skillManifest(manifest, edit)
			if err != nil {
				return err
			}
			if err := store.writeSkillMember(ctx, tx, uploads, item.OwnerID, path.Join(item.Path, "SKILL.md"), data); err != nil {
				return err
			}
		}
		rows, err := store.readTreeEntries(ctx, tx.Client(), item.OwnerID, item.Path, s.values().Limits().TreeEntries)
		var size int64
		for _, r := range rows {
			size += r.size
		}
		if size > int64(s.values().Limits().TreeBytes) {
			return ErrTreeLimit
		}
		return err
	})
	if err != nil {
		return LibrarySkill{}, err
	}
	return s.GetLibrarySkill(ctx, actor, id)
}
func (s *ScopedStore) writeSkillMember(ctx context.Context, tx *ent.Tx, uploads *[]string, owner, target string, data []byte) error {
	if err := s.kind.validatePackPath(target, false); err != nil {
		return err
	}
	if packSkillManifest(target) {
		if err := ValidateSkillManifest(ctx, bytes.NewReader(data)); err != nil {
			return err
		}
	}
	if err := s.checkSize(FileKind(data), int64(len(data))); err != nil {
		return err
	}
	if err := s.makeDirs(ctx, tx, owner, path.Dir(target), 0755); err != nil {
		return err
	}
	entry, err := s.findFile(ctx, tx.Client(), owner, target)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	exists := err == nil
	if exists && entry.digest == nil {
		return fs.ErrExist
	}
	if exists {
		_, err = s.replaceFileBytes(ctx, tx, owner, entry, data, uploads)
		return err
	}
	now := time.Now()
	if err := s.checkQuota(ctx, tx.Client(), owner, int64(len(data)), now.UnixMilli()); err != nil {
		return err
	}
	key, err := s.putBlob(ctx, tx, data, now.UnixMilli(), uploads)
	if err != nil {
		return err
	}
	entry = fileEntry{Entry: Entry{Path: target, Mode: 0644, Modified: now}, digest: &key, header: documentHeader(data)}
	return s.createFiles(ctx, tx, owner, []fileEntry{entry})
}
