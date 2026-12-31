package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path"

	ent "clara/ent/cloud"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
)

type CreatePageInput struct {
	ParentID, Kind, Title, Description, Markdown string
	Tags                                         []string
	FrontmatterJSON                              *string
}

type UpdatePageInput struct {
	BaseRevision                  int64
	BaseMetadataRevision          *int64
	SessionID, Title, Description string
	Tags                          []string
	FrontmatterJSON               *string
}

func (s *Service) CreatePage(ctx context.Context, actor string, input CreatePageInput) (Page, error) {
	ctx = store.WithoutDebugLogging(ctx)
	switch input.Kind {
	case "":
		input.Kind = "page"
	case "page", "memory", "skill":
	default:
		return Page{}, fs.ErrInvalid
	}
	fields, err := changeLabels(map[string]any{"type": input.Kind}, Page{Kind: input.Kind}, input.Title, input.Description, input.Tags, input.FrontmatterJSON)
	if err != nil {
		return Page{}, err
	}
	doc := blob.EditorDocument{Fields: fields, Markdown: input.Markdown}
	data, err := doc.Bytes(true)
	if err != nil {
		return Page{}, err
	}
	if err := s.Blobs.CheckFile(data); err != nil {
		return Page{}, err
	}
	document, err := ParseEditorMarkdown(ctx, input.Markdown)
	if err != nil {
		return Page{}, err
	}
	base, err := documentName(fields["title"].(string), input.Kind)
	if err != nil {
		return Page{}, err
	}
	folder, err := s.Blobs.LibraryFolder(ctx, actor, input.ParentID)
	if err != nil {
		return Page{}, err
	}
	var created source
	err = s.Blobs.WriteKnowledge(ctx, actor, folder.OwnerID, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		parent, err := s.Blobs.FolderTx(ctx, tx, actor, input.ParentID)
		if err != nil {
			return err
		}
		if parent.OwnerID != folder.OwnerID {
			return ErrConflict
		}
		target := path.Join(parent.Path, base)
		if input.Kind == "skill" {
			if _, err := writer.Stat(target); err == nil {
				return fs.ErrExist
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		if err := writer.Write(documentPath(input.Kind, target), data); err != nil {
			return err
		}
		node, err := writer.Stat(target)
		if err != nil {
			return err
		}
		created, err = s.resolve(ctx, tx.Client(), actor, node.ID, false)
		if err == nil && created.node.Kind != input.Kind {
			return fs.ErrInvalid
		}
		return err
	})
	if err != nil {
		return Page{}, normalizeError(err)
	}
	ed, unlock := s.lock(created.node.ID)
	defer unlock()
	if ed.page.ID == "" {
		if err := ed.reset(created, doc, document); err != nil {
			return Page{}, err
		}
	}
	return ed.snapshot(created.node), nil
}

func (s *Service) GetPage(ctx context.Context, actor, pageID string) (Page, error) {
	ed, unlock := s.lock(pageID)
	defer unlock()
	src, err := s.load(ctx, ed, actor, pageID, false)
	if err != nil {
		return Page{}, err
	}
	return ed.snapshot(src.node), nil
}

func (s *Service) UpdatePage(ctx context.Context, actor, pageID string, input UpdatePageInput) (Page, error) {
	ed, unlock := s.lock(pageID)
	defer unlock()
	src, err := s.load(ctx, ed, actor, pageID, true)
	if err != nil {
		return Page{}, err
	}
	current := ed.snapshot(src.node)
	if input.SessionID != current.SessionID || input.BaseRevision < 0 || input.BaseRevision > current.Revision ||
		input.BaseMetadataRevision == nil || *input.BaseMetadataRevision != current.MetadataRevision {
		return Page{}, ErrConflict
	}
	updated := ed.doc
	updated.Fields, err = changeLabels(updated.Fields, current, input.Title, input.Description, input.Tags, input.FrontmatterJSON)
	if err != nil {
		return Page{}, err
	}
	newPath := src.node.Path
	title := documentLabels(updated.Fields, src.node.Name, src.node.Kind).Title
	if title != current.Title {
		if !current.CanRename {
			return Page{}, fs.ErrPermission
		}
		base, err := documentName(title, current.Kind)
		if err != nil {
			return Page{}, err
		}
		newPath = path.Join(path.Dir(src.node.Path), base)
	}
	page, err := s.publish(ctx, ed, actor, src, newPath, updated, current.Document, true)
	if err != nil {
		return Page{}, err
	}
	ed.page.MetadataRevision++
	page.MetadataRevision = ed.page.MetadataRevision
	ed.notify()
	return page, nil
}

func (s *Service) load(ctx context.Context, ed *session, actor, pageID string, write bool) (source, error) {
	src, err := s.readSource(ctx, actor, pageID, write)
	if err != nil {
		return source{}, err
	}
	if ed.version != src.version() {
		raw, err := s.Blobs.ReadDownload(ctx, src.content)
		if err != nil {
			return source{}, err
		}
		doc, err := blob.ParseEditorDocument(string(raw))
		if err != nil {
			return source{}, err
		}
		document, err := ParseEditorMarkdown(ctx, doc.Markdown)
		if err != nil {
			return source{}, err
		}
		if err := ed.reset(src, doc, document); err != nil {
			return source{}, err
		}
	}
	return src, nil
}

// Publish only if the actor still has access to this exact version after
// acquiring the storage lock. A concurrent file write wins over a stale edit.
func (s *Service) publish(ctx context.Context, ed *session, actor string, src source, target string, doc blob.EditorDocument, document json.RawMessage, metadata bool) (Page, error) {
	raw, err := doc.Bytes(metadata)
	if err != nil {
		return Page{}, err
	}
	if err := s.Blobs.CheckFile(raw); err != nil {
		return Page{}, err
	}
	page, err := pageFromDocument(doc, document, src.node)
	if err != nil {
		return Page{}, err
	}
	var saved source
	err = s.Blobs.WriteKnowledge(store.WithoutDebugLogging(ctx), actor, src.node.OwnerID, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		current, err := s.resolve(ctx, tx.Client(), actor, src.node.ID, true)
		if err != nil {
			return err
		}
		if current.node.OwnerID != src.node.OwnerID || current.version() != src.version() {
			return ErrConflict
		}
		if target != current.node.Path {
			if !current.node.CanRename {
				return fs.ErrPermission
			}
			if err := writer.Move(current.node.Path, target); err != nil {
				return err
			}
		}
		if err := writer.Replace(documentPath(current.node.Kind, target), raw); err != nil {
			return err
		}
		saved, err = s.resolve(ctx, tx.Client(), actor, src.node.ID, true)
		if err == nil && saved.node.Kind != src.node.Kind {
			return fs.ErrInvalid
		}
		return err
	})
	if err != nil {
		return Page{}, normalizeError(err)
	}
	page.Revision, page.MetadataRevision, page.SessionID = ed.page.Revision, ed.page.MetadataRevision, ed.page.SessionID
	ed.version, ed.doc, ed.page = saved.version(), doc, page
	return ed.snapshot(saved.node), nil
}
