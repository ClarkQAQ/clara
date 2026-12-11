package blob

import (
	"context"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"clara/internal/db/ent"
	"clara/internal/id"
)

type LibraryMemoryFields struct {
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Markdown    string   `json:"markdown"`
}

type LibraryMemoryDocument struct {
	Entry LibraryEntry `json:"entry"`
	LibraryMemoryFields
	Revision string `json:"-"`
}

func readLibraryMemoryFields(document frontmatter, metadata map[string]any, name string) LibraryMemoryFields {
	result := LibraryMemoryFields{Tags: []string{}, Markdown: document.body}
	result.Title, _ = metadata["title"].(string)
	if strings.TrimSpace(result.Title) == "" {
		result.Title, _ = metadata["name"].(string)
	}
	if strings.TrimSpace(result.Title) == "" {
		result.Title = strings.TrimSuffix(path.Base(name), path.Ext(name))
	}
	result.Description, _ = metadata["description"].(string)
	switch tags := metadata["tags"].(type) {
	case []string:
		result.Tags = append(result.Tags, tags...)
	case []any:
		for _, value := range tags {
			if tag, ok := value.(string); ok {
				result.Tags = append(result.Tags, tag)
			}
		}
	}
	return result
}

func editLibraryMemory(raw, name string, edit LibraryMemoryFields, creating bool) ([]byte, error) {
	document, fields := mapFrontmatter(raw, documentFrontmatterLimit)
	previous := readLibraryMemoryFields(document, fields, name)
	edit.Title = strings.TrimSpace(edit.Title)
	if edit.Title == "" {
		return nil, fs.ErrInvalid
	}
	titleChanged := creating || strings.TrimSpace(previous.Title) != edit.Title
	descriptionChanged := previous.Description != edit.Description
	tagsChanged := !slices.Equal(previous.Tags, edit.Tags)
	if titleChanged && !validMemoryLabel(edit.Title, documentTitleLimit) ||
		descriptionChanged && !validMemoryLabel(edit.Description, documentDescriptionLimit) {
		return nil, fs.ErrInvalid
	}
	if creating {
		fields["type"] = "Memory"
	}
	if titleChanged {
		fields["title"] = edit.Title
	}
	if descriptionChanged {
		fields["description"] = edit.Description
	}
	if tagsChanged {
		if len(edit.Tags) > documentTagsLimit {
			return nil, fs.ErrInvalid
		}
		for _, tag := range edit.Tags {
			if strings.TrimSpace(tag) == "" || !validMemoryLabel(tag, documentTagLimit) {
				return nil, fs.ErrInvalid
			}
		}
		if len(edit.Tags) == 0 {
			delete(fields, "tags")
		} else {
			fields["tags"] = edit.Tags
		}
	}
	updateHeader := titleChanged || descriptionChanged || tagsChanged
	if !updateHeader && document.header == "" {
		nested, _ := mapFrontmatter(edit.Markdown, documentFrontmatterLimit)
		if nested.header != "" {
			fields["title"] = previous.Title
			updateHeader = true
		}
	}
	if updateHeader {
		var err error
		document.header, err = encodeFrontmatter(document.delimiter, fields)
		if err != nil {
			return nil, err
		}
		if len(document.header) > documentFrontmatterLimit {
			return nil, ErrTreeLimit
		}
	}
	if document.header != "" && edit.Markdown != "" && !strings.HasSuffix(document.header, "\n") {
		document.header += "\n"
	}
	return []byte(document.header + edit.Markdown), nil
}

func validMemoryLabel(value string, limit int) bool {
	return utf8.ValidString(value) && !strings.ContainsRune(value, 0) && utf8.RuneCountInString(value) <= limit
}

func libraryMemoryView(entry LibraryEntry, body []byte, revision string) LibraryMemoryDocument {
	document, fields := mapFrontmatter(string(body), documentFrontmatterLimit)
	return LibraryMemoryDocument{
		Entry: entry, LibraryMemoryFields: readLibraryMemoryFields(document, fields, entry.Path), Revision: revision,
	}
}

func (s *Store) libraryMemoryNode(ctx context.Context, tx *ent.Tx, actor, id string) (LibraryEntry, fileEntry, error) {
	item, err := s.LibraryEntryTx(ctx, tx, actor, id)
	if err != nil {
		return item, fileEntry{}, err
	}
	if item.Scope != Index || item.Kind != "memory" {
		return item, fileEntry{}, fs.ErrNotExist
	}
	node, err := s.Scope(Index).findFile(ctx, tx.Client(), item.OwnerID, item.Path)
	if err == nil && node.digest == nil {
		err = fs.ErrNotExist
	}
	return item, node, err
}

func (s *Store) GetLibraryMemory(ctx context.Context, actor, id string) (LibraryMemoryDocument, error) {
	var result LibraryMemoryDocument
	s.mu.RLock()
	defer s.mu.RUnlock()
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		item, node, err := s.libraryMemoryNode(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		body, err := s.readFileBlob(ctx, node.Path, *node.digest, node.Size, node.checksum)
		if err == nil {
			result = libraryMemoryView(item, body, *node.digest)
		}
		return err
	})
	return result, err
}

func (s *Store) CreateLibraryMemory(ctx context.Context, actor, parentID string, fields LibraryMemoryFields) (LibraryMemoryDocument, error) {
	var result LibraryMemoryDocument
	folder, err := s.LibraryFolder(ctx, actor, parentID)
	if err != nil {
		return result, err
	}
	var parent int64
	if folder.ID != "root" {
		parent, err = ResolveFileID(ctx, s.db.Client, folder.ID)
		if err != nil {
			return result, err
		}
	}
	ctx = WithLibraryLocation(ctx, parent)
	name := "/" + id.New("memory") + ".md"
	body, err := editLibraryMemory("", name, fields, true)
	if err != nil {
		return result, err
	}
	store := s.Scope(Index)
	if err := store.validateIndexDocument(body); err != nil {
		return result, err
	}
	err = s.writeUploads(ctx, actor, func(tx *ent.Tx, uploads *[]string) error {
		now := time.Now()
		if err := store.checkQuota(ctx, tx.Client(), actor, int64(len(body)), now.UnixMilli()); err != nil {
			return err
		}
		digest, err := s.putBlob(ctx, tx, body, now.UnixMilli(), uploads)
		if err != nil {
			return err
		}
		if err := putIndexDocument(ctx, tx, digest, body); err != nil {
			return err
		}
		node := fileEntry{Entry: Entry{Path: name, Mode: 0600, Modified: now}, digest: &digest, text: searchableBytes(body)}
		if err := store.createFiles(ctx, tx, actor, []fileEntry{node}); err != nil {
			return err
		}
		node, err = store.findFile(ctx, tx.Client(), actor, name)
		if err != nil {
			return err
		}
		item, err := s.LibraryEntryTx(ctx, tx, actor, node.ID)
		if err == nil {
			result = libraryMemoryView(item, body, digest)
		}
		return err
	})
	return result, err
}

func (s *Store) SaveLibraryMemory(ctx context.Context, actor, id, revision string, fields LibraryMemoryFields) (LibraryMemoryDocument, error) {
	var result LibraryMemoryDocument
	if revision == "" {
		return result, ErrVersionConflict
	}
	store := s.Scope(Index)
	err := s.writeUploads(ctx, actor, func(tx *ent.Tx, uploads *[]string) error {
		item, node, err := s.libraryMemoryNode(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		if !item.CanEditContent {
			return fs.ErrPermission
		}
		if *node.digest != revision {
			return ErrVersionConflict
		}
		original, err := s.readFileBlob(ctx, node.Path, *node.digest, node.Size, node.checksum)
		if err != nil {
			return err
		}
		body, err := editLibraryMemory(string(original), node.Path, fields, false)
		if err != nil {
			return err
		}
		if err := store.validateIndexDocument(body); err != nil {
			return err
		}
		digest, err := store.replaceFileBytes(ctx, tx, actor, node, body, uploads)
		if err != nil {
			return err
		}
		if err := putIndexDocument(ctx, tx, digest, body); err != nil {
			return err
		}
		item, err = s.LibraryEntryTx(ctx, tx, actor, id)
		if err == nil {
			result = libraryMemoryView(item, body, digest)
		}
		return err
	})
	return result, err
}
