package knowledge

import (
	"context"
	"encoding/json"
	"io/fs"
	"path"
	"sync"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/internal/apperror"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
)

const (
	RoleOwner  = "owner"
	RoleEditor = "editor"
	RoleViewer = "viewer"
)

var ErrConflict = apperror.New("knowledge_page_changed", "The document has changed")

type Service struct {
	DB    *store.Store
	Blobs *blob.Store

	mu        sync.Mutex
	sessions  map[string]*session
	manifests map[string]string
}

func New(db *store.Store, blobs *blob.Store) *Service {
	return &Service{DB: db, Blobs: blobs, sessions: make(map[string]*session), manifests: make(map[string]string)}
}

type Page struct {
	ID, Kind, Role, ParentID, Title, Description, Markdown string
	SessionID, FrontmatterJSON                             string
	Document                                               json.RawMessage
	Tags                                                   []string
	Revision, CreatedAt, UpdatedAt, MetadataRevision       int64
	CanRename                                              bool
}

func AuthorizeAccount(ctx context.Context, client *ent.Client, actor string) error {
	exists, err := client.Account.Query().Where(account.IDEQ(actor), account.DisabledEQ(false)).Exist(ctx)
	if err == nil && !exists {
		return fs.ErrNotExist
	}
	return err
}

func (s *Service) pageNode(ctx context.Context, c *ent.Client, actor, pageID string, write bool) (blob.LibraryEntry, error) {
	item, err := s.Blobs.LibraryEntryClient(ctx, c, actor, pageID)
	if err != nil {
		return item, err
	}
	if item.Kind != "page" && item.Kind != "memory" && item.Kind != "skill" {
		return item, fs.ErrNotExist
	}
	if write && item.Role != RoleOwner && item.Role != RoleEditor {
		return item, fs.ErrPermission
	}
	err = s.Blobs.LibraryActions(ctx, actor, &item)
	return item, err
}

// WatchPageStorage follows the owner's file mutations and the reader's grant changes.
func (s *Service) WatchPageStorage(ctx context.Context, actor, pageID string) (<-chan struct{}, func(), error) {
	item, err := s.pageNode(ctx, s.DB.Client, actor, pageID, false)
	if err != nil {
		return nil, nil, err
	}
	changes, stop := s.DB.WatchStorage(item.OwnerID, actor)
	return changes, stop, nil
}

func (s *Service) AuthorizeReference(ctx context.Context, c *ent.Client, actor, pageID string, write bool) error {
	_, err := s.pageNode(ctx, c, actor, pageID, write)
	return err
}

func documentPath(kind, name string) string {
	if kind == "skill" {
		return path.Join(name, "SKILL.md")
	}
	return name
}

// A manifest is edited using the directory's identity. Its own file ID also
// participates in the version so replacing the manifest resets the session.
type source struct {
	node    blob.LibraryEntry
	content blob.DownloadContent
}

type fileVersion struct {
	id, path, digest, kind string
	modified               int64
}

func (src source) version() fileVersion {
	return fileVersion{src.content.ID, src.content.Path, src.content.Revision, src.node.Kind, src.content.Modified.UnixMilli()}
}

func (s *Service) resolve(ctx context.Context, client *ent.Client, actor, pageID string, write bool) (source, error) {
	node, err := s.pageNode(ctx, client, actor, pageID, write)
	if err != nil {
		return source{}, err
	}
	content, err := s.Blobs.KnowledgeContent(ctx, client, node.OwnerID, documentPath(node.Kind, node.Path))
	if err != nil {
		return source{}, err
	}
	if node.Kind != "skill" && content.ID != pageID {
		return source{}, ErrConflict
	}
	return source{node, content}, nil
}

func (s *Service) readSource(ctx context.Context, actor, pageID string, write bool) (source, error) {
	var src source
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		var err error
		src, err = s.resolve(ctx, tx.Client(), actor, pageID, write)
		return err
	})
	return src, err
}

func normalizeError(err error) error {
	if ent.IsNotFound(err) {
		return fs.ErrNotExist
	}
	if ent.IsConstraintError(err) {
		return fs.ErrExist
	}
	return err
}
