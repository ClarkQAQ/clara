package blob

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"mime"
	"path"
	"slices"
	"strings"
	"sync"

	"clara/internal/db/ent"
	"clara/internal/db/ent/file"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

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
	if node.OkfHeader == "" {
		return ""
	}
	_, title, _, _ := documentMetadata(node.OkfHeader)
	return title
}

var libraryCollators = sync.Pool{New: func() any {
	return collate.New(language.Chinese, collate.Numeric, collate.IgnoreCase)
}}

func librarySortKey(name string) []byte {
	order := libraryCollators.Get().(*collate.Collator)
	defer libraryCollators.Put(order)
	return order.KeyFromString(new(collate.Buffer), name)
}

func (s *ScopedStore) syncLibraryNode(ctx context.Context, client *ent.Client, node *ent.File) error {
	name := string(node.Path)
	if name == "/" {
		return nil
	}
	dir := fs.FileMode(node.Mode).IsDir()
	label := path.Base(name)
	kind, source, parent := "", node.LibrarySource, path.Dir(name)
	modified := node.ModifiedAt
	if s.kind != Space {
		return nil
	}
	if dir {
		kind = "folder"
		if isSkillHeader(node.OkfHeader) {
			kind = "skill"
		}
	} else {
		kind, _ = libraryMedia(name)
		if strings.EqualFold(path.Ext(name), ".md") {
			labels := readDocumentLabels(node.OkfHeader)
			if skillManifestPath(name) && parent != "/" && isSkillHeader(node.OkfHeader) {
				kind = ""
			}
			switch labels.Type {
			case "page", "memory":
				kind = labels.Type
			}
		}
	}
	if source == "" {
		source = "created"
		if !dir && s.kind == Space {
			source = "uploaded"
		}
		var meta map[string]any
		_ = json.Unmarshal(node.Meta, &meta)
		if origin, _ := meta["source"].(string); origin == "generated" || origin == "uploaded" {
			source = origin
		}
	}
	parentID := int64(0)
	if parent != "/" {
		parentNode, err := client.File.Query().Where(file.AccountIDEQ(node.AccountID), file.NamespaceEQ(node.Namespace), filePath(parent)).Select(file.FieldID).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if parentNode != nil {
			parentID = parentNode.ID
		}
	}
	created := node.CreatedAt
	if created == 0 {
		created = node.ModifiedAt
	}
	label = strings.ToValidUTF8(label, "\uFFFD")
	sortKey := node.LibrarySortKey
	if sortKey == nil || node.LibraryName != label {
		sortKey = librarySortKey(label)
	}
	if node.LibraryName == label && bytes.Equal(node.LibrarySortKey, sortKey) && node.LibraryParentID == parentID &&
		node.MediaClass == kind && node.LibrarySource == source && node.CreatedAt == created && node.ModifiedAt == modified {
		return nil
	}
	err := client.File.UpdateOneID(node.ID).SetMediaClass(kind).SetLibraryName(label).SetLibrarySortKey(sortKey).SetLibrarySource(source).
		SetLibraryParentID(parentID).SetCreatedAt(created).SetModifiedAt(modified).Exec(ctx)
	if err == nil {
		node.LibraryName = label
		node.LibrarySortKey = sortKey
		node.MediaClass = kind
		node.LibraryParentID = parentID
		node.LibrarySource = source
		node.CreatedAt = created
		node.ModifiedAt = modified
	}
	return err
}
