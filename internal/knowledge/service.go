package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"clara/internal/apperror"
	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/account"
	"clara/internal/db/ent/storagegrant"
	"clara/internal/db/ent/wikipage"
	"clara/internal/db/ent/wikispace"
	"clara/internal/db/entstore"
)

const (
	RoleOwner  = "owner"
	RoleEditor = "editor"
	RoleViewer = "viewer"

	pageSize = 50
)

var ErrConflict = apperror.New("knowledge_page_changed", "The page revision has changed")
var ErrNotEmpty = apperror.New("knowledge_page_has_children", "Move or delete child pages first")

type Service struct {
	DB    *entstore.Store
	Blobs *blob.Store
}

func New(db *entstore.Store, blobs *blob.Store) *Service {
	return &Service{DB: db, Blobs: blobs}
}

type Space struct {
	ID, OwnerID, Name, Description, Role              string
	CreatedAt, UpdatedAt, DeletedAt, MetadataRevision int64
	Shared                                            bool
	Markdown                                          *string
	storageNodeID                                     int64
}

type SpaceList struct {
	Spaces     []Space
	NextCursor string
}

type Member struct {
	SpaceID, AccountID, Email, DisplayName, Role string
	CreatedAt, JoinedAt                          int64
}

type Invitation struct {
	Space  Space
	Member Member
}

type InvitationList struct {
	Invitations []Invitation
	NextCursor  string
}

type Page struct {
	ID, SpaceID, ParentID, Title, Description, Markdown         string
	Document                                                    json.RawMessage
	Tags                                                        []string
	Revision, CreatedAt, UpdatedAt, DeletedAt, MetadataRevision int64
}

type PageList struct {
	Pages      []Page
	NextCursor string
}

func AuthorizeAccount(ctx context.Context, client *ent.Client, actor string) error {
	exists, err := client.Account.Query().Where(account.IDEQ(actor), account.DisabledEQ(false)).Exist(ctx)
	if err == nil && !exists {
		return fs.ErrNotExist
	}
	return err
}

func (s *Service) AuthorizeReference(ctx context.Context, client *ent.Client, actor, spaceID, pageID string, write bool) error {
	_, _, err := authorizedSpace(ctx, client, actor, spaceID, write, false)
	if err != nil || pageID == "" {
		return err
	}
	exists, err := client.WikiPage.Query().Where(wikipage.IDEQ(pageID), wikipage.SpaceIDEQ(spaceID), wikipage.DeletedAtEQ(0)).Exist(ctx)
	if err == nil && !exists {
		return fs.ErrNotExist
	}
	return err
}

func authorizedPage(ctx context.Context, client *ent.Client, actor, spaceID, pageID string, write bool) (*ent.WikiPage, error) {
	if pageID == "" {
		return nil, fs.ErrInvalid
	}
	if _, _, err := authorizedSpace(ctx, client, actor, spaceID, write, false); err != nil {
		return nil, err
	}
	return loadPage(ctx, client, spaceID, pageID, false)
}

func authorizedSpace(ctx context.Context, client *ent.Client, actor, spaceID string, write, deleted bool) (*ent.WikiSpace, string, error) {
	if err := AuthorizeAccount(ctx, client, actor); err != nil {
		return nil, "", err
	}
	query := client.WikiSpace.Query().Where(wikispace.IDEQ(spaceID))
	if deleted {
		query.Where(wikispace.DeletedAtGT(0))
	} else {
		query.Where(wikispace.DeletedAtEQ(0))
	}
	space, err := query.Only(ctx)
	if err != nil {
		return nil, "", normalizeError(err)
	}
	if space.OwnerID == actor {
		return space, RoleOwner, nil
	}
	if deleted {
		return nil, "", fs.ErrNotExist
	}
	member, err := client.StorageGrant.Query().Where(storagegrant.NodeIDEQ(space.StorageNodeID), storagegrant.OwnerIDEQ(space.OwnerID),
		storagegrant.AccountIDEQ(actor), storagegrant.JoinedAtGT(0)).Only(ctx)
	if err != nil {
		return nil, "", normalizeError(err)
	}
	if write && member.Role != RoleEditor {
		return nil, "", fs.ErrPermission
	}
	return space, member.Role, nil
}

func loadPage(ctx context.Context, client *ent.Client, spaceID, pageID string, deleted bool) (*ent.WikiPage, error) {
	query := client.WikiPage.Query().Where(wikipage.IDEQ(pageID), wikipage.SpaceIDEQ(spaceID))
	if deleted {
		query.Where(wikipage.DeletedAtGT(0))
	} else {
		query.Where(wikipage.DeletedAtEQ(0))
	}
	page, err := query.Only(ctx)
	return page, normalizeError(err)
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

func (s *Service) ownerOf(ctx context.Context, spaceID string) (string, error) {
	space, err := s.DB.WikiSpace.Get(ctx, spaceID)
	if err != nil {
		return "", normalizeError(err)
	}
	return space.OwnerID, nil
}

func (s *Service) ownerWrite(ctx context.Context, spaceID string, write func(*ent.Tx) error) error {
	owner, err := s.ownerOf(ctx, spaceID)
	if err != nil {
		return err
	}
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, owner); err != nil {
			return normalizeError(err)
		}
		return normalizeError(write(tx))
	})
}

func (s *Service) pageWrite(ctx context.Context, spaceID string, write func(*ent.Tx, *blob.KnowledgeWriter) error) error {
	owner, err := s.ownerOf(ctx, spaceID)
	if err != nil {
		return err
	}
	return normalizeError(s.Blobs.WriteKnowledge(ctx, owner, write))
}

func toSpace(space *ent.WikiSpace, role string, shared bool) Space {
	return Space{ID: space.ID, OwnerID: space.OwnerID, Name: space.Name, Description: space.Description, Role: role,
		CreatedAt: space.CreatedAt, UpdatedAt: space.UpdatedAt, DeletedAt: space.DeletedAt, Shared: shared,
		MetadataRevision: space.MetadataRevision, storageNodeID: space.StorageNodeID}
}

func toPage(page *ent.WikiPage) Page {
	return Page{ID: page.ID, SpaceID: page.SpaceID, ParentID: page.ParentID, Title: page.Title,
		Description: page.Description, Tags: page.Tags, Document: page.Document, Revision: page.Revision,
		CreatedAt: page.CreatedAt, UpdatedAt: page.UpdatedAt, DeletedAt: page.DeletedAt, MetadataRevision: page.MetadataRevision}
}

func toPageSummary(page *ent.WikiPage) Page {
	result := toPage(page)
	result.Document = nil
	return result
}

func cleanField(text string, limit int, required bool) (string, error) {
	text = strings.TrimSpace(text)
	if !utf8.ValidString(text) || len(text) > limit || strings.IndexFunc(text, unicode.IsControl) >= 0 || (required && text == "") {
		return "", fs.ErrInvalid
	}
	return text, nil
}

func cleanBody(body string, limit int) error {
	if !utf8.ValidString(body) || strings.ContainsRune(body, 0) || len(body) > limit {
		return fs.ErrInvalid
	}
	return nil
}

func cleanLabels(title, description string) (string, string, error) {
	title, err := cleanField(title, 600, true)
	if err != nil {
		return "", "", err
	}
	description = strings.TrimSpace(description)
	if err := cleanBody(description, 4000); err != nil {
		return "", "", err
	}
	return title, description, nil
}

func cleanTags(tags []string) ([]string, error) {
	if len(tags) > 20 {
		return nil, fs.ErrInvalid
	}
	result := make([]string, 0, len(tags))
	for _, tag := range tags {
		value, err := cleanField(tag, 120, true)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(result, value) {
			result = append(result, value)
		}
	}
	return result, nil
}

func cursorKey(fields ...string) string {
	hash := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	return base64.RawURLEncoding.EncodeToString(hash[:16]) + "."
}

func encodeCursor(key, value string) string {
	return key + base64.RawURLEncoding.EncodeToString([]byte(value))
}

func decodeCursor(key, cursor string) (string, error) {
	if cursor == "" {
		return "", nil
	}
	suffix, ok := strings.CutPrefix(cursor, key)
	if !ok || len(suffix) > 180 {
		return "", fs.ErrInvalid
	}
	value, err := base64.RawURLEncoding.DecodeString(suffix)
	if err != nil {
		return "", fs.ErrInvalid
	}
	return cleanField(string(value), 128, true)
}
