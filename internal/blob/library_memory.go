package blob

import (
	"context"
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	ent "clara/ent/cloud"
	"clara/pkg/util/frontmatter"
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

func readLibraryMemoryFields(document frontmatter.Document, metadata map[string]any, name string) LibraryMemoryFields {
	result := LibraryMemoryFields{Tags: []string{}, Markdown: document.Body}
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
	document, fields := frontmatter.Parse(raw, documentFrontmatterLimit)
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
		fields["type"] = "memory"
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
	if !updateHeader && document.Header == "" {
		nested, _ := frontmatter.Parse(edit.Markdown, documentFrontmatterLimit)
		if nested.Header != "" {
			fields["title"] = previous.Title
			updateHeader = true
		}
	}
	if updateHeader {
		var err error
		document.Header, err = frontmatter.Encode(document.Delimiter, fields)
		if err != nil {
			return nil, err
		}
		if len(document.Header) > documentFrontmatterLimit {
			return nil, ErrTreeLimit
		}
	}
	if document.Header != "" && edit.Markdown != "" && !strings.HasSuffix(document.Header, "\n") {
		document.Header += "\n"
	}
	return []byte(document.Header + edit.Markdown), nil
}

func validMemoryLabel(value string, limit int) bool {
	return utf8.ValidString(value) && !strings.ContainsRune(value, 0) && utf8.RuneCountInString(value) <= limit
}

func libraryMemoryView(entry LibraryEntry, body []byte, revision string) LibraryMemoryDocument {
	document, fields := frontmatter.Parse(string(body), documentFrontmatterLimit)
	return LibraryMemoryDocument{
		Entry: entry, LibraryMemoryFields: readLibraryMemoryFields(document, fields, entry.Path), Revision: revision,
	}
}

func (s *Store) libraryMemoryNode(ctx context.Context, tx *ent.Tx, actor, id string) (LibraryEntry, fileEntry, error) {
	item, err := s.LibraryEntryTx(ctx, tx, actor, id)
	if err != nil {
		return item, fileEntry{}, err
	}
	if item.Scope != Space || item.Kind != "memory" {
		return item, fileEntry{}, fs.ErrNotExist
	}
	node, err := s.Scope(Space).findFile(ctx, tx.Client(), item.OwnerID, item.Path)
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
	parent, err := s.LibraryFolder(ctx, actor, parentID)
	if err != nil {
		return result, err
	}
	base, err := memoryFileName(fields.Title)
	if err != nil {
		return result, err
	}
	body, err := editLibraryMemory("", base, fields, true)
	if err != nil {
		return result, err
	}
	err = s.WriteKnowledge(ctx, actor, parent.OwnerID, func(tx *ent.Tx, w *KnowledgeWriter) error {
		folder, err := s.FolderTx(ctx, tx, actor, parentID)
		if err != nil {
			return err
		}
		if folder.OwnerID != parent.OwnerID {
			return ErrVersionConflict
		}
		target := path.Join(folder.Path, base)
		if err = w.Write(target, body); err != nil {
			return err
		}
		node, err := s.findFile(ctx, tx.Client(), parent.OwnerID, target)
		if err != nil {
			return err
		}
		entry, err := s.LibraryEntryTx(ctx, tx, actor, node.ID)
		if err == nil {
			result = libraryMemoryView(entry, body, *node.digest)
		}
		return err
	})
	return result, err
}

func (s *Store) SaveLibraryMemory(ctx context.Context, actor, id, revision string, fields LibraryMemoryFields) (LibraryMemoryDocument, error) {
	var result LibraryMemoryDocument
	previous, err := s.LibraryEntry(ctx, actor, id)
	if err != nil {
		return result, err
	}
	err = s.WriteKnowledge(ctx, actor, previous.OwnerID, func(tx *ent.Tx, w *KnowledgeWriter) error {
		item, node, err := s.libraryMemoryNode(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		if !item.CanEditContent || item.OwnerID != previous.OwnerID {
			return fs.ErrPermission
		}
		if *node.digest != revision {
			return ErrVersionConflict
		}
		raw, err := w.Read(node.Path)
		if err != nil {
			return err
		}
		body, err := editLibraryMemory(string(raw), node.Path, fields, false)
		if err != nil {
			return err
		}
		base, err := memoryFileName(fields.Title)
		if err != nil {
			return err
		}
		target := path.Join(path.Dir(node.Path), base)
		if target != node.Path {
			if item.Role != "owner" && item.ID == item.ShareID {
				return fs.ErrPermission
			}
			if err = w.Move(node.Path, target); err != nil {
				return err
			}
		}
		if err = w.Replace(target, body); err != nil {
			return err
		}
		current, n, err := s.libraryMemoryNode(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		result = libraryMemoryView(current, body, *n.digest)
		return nil
	})
	return result, err
}

func memoryFileName(title string) (string, error) {
	name := strings.TrimSpace(title) + ".md"
	if strings.ContainsAny(name, "/\\:") || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return "", fs.ErrInvalid
	}
	return name, nil
}
