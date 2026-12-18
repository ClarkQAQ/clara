package blob

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io/fs"
	"mime"
	"path"
	"slices"
	"strings"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/wikiattachment"
	"clara/internal/db/ent/wikipage"
	"clara/internal/db/ent/wikispace"
	"clara/internal/db/entstore"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

type libraryLocationKey struct{}
type libraryLocation struct{ ParentID int64 }

// WithLibraryLocation places a newly created package in the logical folder in
// the same transaction as its domain content.
func WithLibraryLocation(ctx context.Context, parentID int64) context.Context {
	return context.WithValue(ctx, libraryLocationKey{}, libraryLocation{parentID})
}

func libraryMedia(name string) (string, string) {
	ext := strings.ToLower(path.Ext(name))
	media, _, _ := mime.ParseMediaType(mime.TypeByExtension(ext))
	major, _, _ := strings.Cut(media, "/")
	switch {
	case slices.Contains([]string{"image", "audio", "video"}, major):
		return major, media
	case slices.Contains([]string{".zip", ".rar", ".7z", ".tar", ".gz", ".bz2", ".xz"}, ext):
		return "archive", media
	case slices.Contains([]string{".pdf", ".doc", ".docx", ".ppt", ".pptx", ".xls", ".xlsx", ".ods", ".odt", ".odp"}, ext):
		return "document", media
	case major == "text" || slices.Contains([]string{".md", ".yaml", ".yml", ".toml", ".json", ".xml", ".go", ".rs", ".py", ".js", ".ts", ".sh"}, ext):
		return "text", media
	default:
		return "file", media
	}
}

func libraryTitle(node *ent.File) string {
	if Scope(node.Kind) != Index {
		return ""
	}
	_, title, _, _ := documentMetadata(node.SearchText)
	return title
}

func librarySortKey(name string) []byte {
	order := collate.New(language.Chinese, collate.Numeric, collate.IgnoreCase)
	return order.KeyFromString(new(collate.Buffer), name)
}

func (s *ScopedStore) syncLibraryNode(ctx context.Context, client *ent.Client, node *ent.File) error {
	name := string(node.Path)
	if name == "/" {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(name, "/"), "/")
	dir := fs.FileMode(node.Mode).IsDir()
	label := path.Base(name)
	kind, source, parent := "", node.LibrarySource, path.Dir(name)
	modified := node.ModifiedAt
	var spaceID, pageID string
	var root bool
	switch s.kind {
	case Space:
		if underPath(name, "/.agents") {
			return nil
		}
		if dir {
			kind = "folder"
		} else {
			kind, _ = libraryMedia(name)
		}
	case SkillPacks, StickerPacks:
		switch {
		case len(parts) == 1 && dir:
			kind, root = string(s.kind), true
		case s.kind == SkillPacks && len(parts) == 2 && dir:
			kind = "skill"
		case s.kind == SkillPacks:
			return nil
		case dir:
			kind = "folder"
		default:
			kind = "sticker"
		}
	case Index:
		if node.Digest == nil || !fs.FileMode(node.Mode).IsRegular() || !entstore.IsIndexDocumentPath(name) {
			return nil
		}
		kind, root = "memory", true
	case Knowledge:
		spaceID = parts[0]
		switch {
		case len(parts) == 1 && dir:
			kind, root = "space", true
			space, err := client.WikiSpace.Query().Where(wikispace.IDEQ(spaceID)).Only(ctx)
			if ent.IsNotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			label = space.Name
			modified = max(modified, space.UpdatedAt)
		case len(parts) == 4 && parts[1] == "pages" && parts[3] == "page.md":
			kind, pageID = "page", parts[2]
			page, err := client.WikiPage.Query().Where(wikipage.IDEQ(pageID), wikipage.SpaceIDEQ(spaceID)).
				Select(wikipage.FieldTitle, wikipage.FieldUpdatedAt).Only(ctx)
			if ent.IsNotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			label = page.Title
			modified = max(modified, page.UpdatedAt)
			parent = path.Join("/", spaceID)
		case len(parts) == 5 && parts[1] == "pages" && parts[3] == "attachments" && !dir:
			pageID = parts[2]
			parent = path.Join("/", spaceID, "pages", pageID, "page.md")
			var meta map[string]any
			_ = json.Unmarshal(node.Meta, &meta)
			if title, _ := meta["title"].(string); title != "" {
				label = title
			}
			asset, err := client.WikiAttachment.Query().Where(wikiattachment.IDEQ(parts[4]), wikiattachment.PageIDEQ(pageID)).Only(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			if asset != nil {
				label = asset.Name
			}
			kind, _ = libraryMedia(label)
		default:
			return nil
		}
	default:
		return nil
	}
	if source == "" {
		source = "created"
		if !dir && (s.kind == Space || s.kind == StickerPacks) {
			source = "uploaded"
		}
		var meta map[string]any
		_ = json.Unmarshal(node.Meta, &meta)
		if origin, _ := meta["source"].(string); origin == "generated" || origin == "uploaded" {
			source = origin
		}
	}
	parentID := int64(0)
	if root {
		parentID = node.LibraryParentID
		if loc, ok := ctx.Value(libraryLocationKey{}).(libraryLocation); ok && node.LibraryKind == "" {
			parentID = loc.ParentID
			if parentID != 0 {
				ok, err := client.File.Query().Where(file.IDEQ(parentID), file.AccountIDEQ(node.AccountID), file.KindEQ(string(Space)), file.LibraryKindEQ("folder")).Exist(ctx)
				if err != nil {
					return err
				}
				if !ok {
					return fs.ErrNotExist
				}
			}
		}
	} else if parent != "/" {
		var err error
		parentID, err = client.File.Query().Where(file.AccountIDEQ(node.AccountID), file.KindEQ(node.Kind), filePath(parent)).OnlyID(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
	}
	created := node.CreatedAt
	if created == 0 {
		created = node.ModifiedAt
	}
	label = strings.ToValidUTF8(label, "\uFFFD")
	sortKey := node.LibrarySortKey
	if sortKey == nil || node.LibraryName != label || s.kind == Index {
		sortKey = librarySortKey(cmp.Or(libraryTitle(node), label))
	}
	if node.LibraryName == label && bytes.Equal(node.LibrarySortKey, sortKey) && node.LibraryParentID == parentID &&
		node.LibraryKind == kind && node.LibrarySource == source && node.CreatedAt == created && node.ModifiedAt == modified &&
		node.LibrarySpaceID == spaceID && node.LibraryPageID == pageID {
		return nil
	}
	err := client.File.UpdateOneID(node.ID).SetLibraryKind(kind).SetLibraryName(label).SetLibrarySortKey(sortKey).SetLibrarySource(source).
		SetLibraryParentID(parentID).SetCreatedAt(created).SetModifiedAt(modified).SetLibrarySpaceID(spaceID).SetLibraryPageID(pageID).Exec(ctx)
	if err == nil {
		node.LibraryName = label
		node.LibrarySortKey = sortKey
		node.LibraryKind = kind
		node.LibraryParentID = parentID
		node.LibrarySource = source
		node.CreatedAt = created
		node.ModifiedAt = modified
		node.LibrarySpaceID = spaceID
		node.LibraryPageID = pageID
	}
	return err
}

// BackfillLibraryCatalog indexes existing files in place before serving the library.
func (s *Store) BackfillLibraryCatalog(ctx context.Context) error {
	ctx = entstore.WithoutDebugLogging(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.migrateMetadataSearch(ctx); err != nil {
		return err
	}
	if err := s.db.Write(ctx, func(tx *ent.Tx) error {
		return tx.File.Update().Where(file.KindEQ(string(Memory)), file.Or(
			file.LibraryKindNEQ(""), file.LibraryNameNEQ(""), file.LibrarySourceNEQ(""), file.LibraryParentIDNEQ(0),
		)).SetLibraryKind("").SetLibraryName("").ClearLibrarySortKey().SetLibrarySource("").SetLibraryParentID(0).Exec(ctx)
	}); err != nil {
		return err
	}
	var after int64
	for {
		var rows []*ent.File
		err := s.db.Write(ctx, func(tx *ent.Tx) error {
			var err error
			rows, err = tx.File.Query().Where(file.IDGT(after),
				file.KindIn(string(Space), string(Knowledge), string(SkillPacks), string(StickerPacks), string(Index)),
				file.Or(
					file.And(file.LibraryHiddenEQ(false), file.LibraryKindIn("", "space", "page")),
					file.And(file.LibraryKindNEQ(""), file.LibrarySortKeyIsNil()),
				)).
				Order(ent.Asc(file.FieldID)).Limit(fileBatchSize).All(ctx)
			if err != nil {
				return err
			}
			for _, node := range rows {
				store := s.Scope(Scope(node.Kind))
				oldName := node.LibraryName
				if err := store.syncLibraryNode(ctx, tx.Client(), node); err != nil {
					return err
				}
				if node.LibraryName != oldName {
					if err := store.indexNodeTerms(ctx, tx, node); err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err != nil || len(rows) < fileBatchSize {
			return err
		}
		after = rows[len(rows)-1].ID
	}
}
