package agentfs

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"clara/internal/selected/storage/cloud"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
)

type searchInput struct {
	Path   string `json:"path,omitempty" description:"An account search root. Omit to search all available account roots."`
	Query  string `json:"query,omitempty" description:"A keyword or phrase for file names, paths and metadata. Required when searching conversation attachments."`
	Type   string `json:"type,omitempty" description:"Filter by OKF type, e.g. page, memory or skill. Omit query to list all matching documents."`
	Cursor string `json:"cursor,omitempty" description:"The next_cursor from a result with the same root, query, and type."`
}

type searchResultHit struct {
	ID          string   `json:"id,omitempty"`
	Name        string   `json:"name"`
	Size        int64    `json:"size"`
	Path        string   `json:"path"`
	Kind        string   `json:"kind"`
	Type        string   `json:"type,omitempty"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Snippet     string   `json:"snippet,omitempty"`
}

type searchResults struct {
	Hits       []searchResultHit `json:"hits"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

func (f *fileTools) Search() tool.Tool {
	return f.describePaths(tool.Func(tool.Definition{Name: "search", OutputSchema: tool.ResultSchema[searchResults](),
		Description: "Search account file names, paths, and metadata, including titles, descriptions and tags. File bodies are excluded. Filter by OKF type with or without keywords. Use clara__library__search to match body text. Use read or clara__library__stat on matching paths. A skill directory contains its SKILL.md. Continue with next_cursor.",
		Effects:     []tool.Effect{tool.EffectRead}, ParallelSafe: true}, f.storage.indexedSearch))
}

func (f Files) indexedSearch(ctx context.Context, in searchInput) (tool.Result, error) {
	if in.Path == "" {
		in.Path = "local:///"
	}
	target, err := f.target(corefs.Path(in.Path))
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	if target.Scheme != "local" {
		return tool.ErrorResult("Library searches require an account storage path. Use shell on the device to search remote files."), nil
	}
	page, err := f.namespace().search(ctx, target.Path, in.Query, in.Type, in.Cursor, 12)
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	hits := make([]searchResultHit, 0, len(page.Hits))
	for _, hit := range page.Hits {
		kind := "file"
		if hit.Mode.IsDir() {
			kind = "directory"
		}
		docType, _ := hit.Meta["type"].(string)
		title, _ := hit.Meta["title"].(string)
		if title == "" {
			title, _ = hit.Meta["name"].(string)
		}
		if title == "" {
			title = hit.Name
		}
		description, _ := hit.Meta["description"].(string)
		hits = append(hits, searchResultHit{ID: hit.ID, Name: path.Base(hit.Path), Size: hit.Size,
			Path: (Target{Scheme: "local", Path: hit.Path}).String(), Kind: kind, Type: docType,
			Title: searchTextLimit(title, 240), Description: searchTextLimit(description, 600),
			Tags: searchTags(hit.Meta["tags"]), Snippet: searchTextLimit(hit.Snippet, 480),
		})
	}
	encoded, err := json.Marshal(searchResults{hits, page.NextCursor})
	if err != nil {
		return tool.Result{}, err
	}
	return tool.TextResult(string(encoded)), nil
}

func searchTextLimit(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit] + "…"
}

func searchTags(value any) []string {
	var tags []string
	switch items := value.(type) {
	case []string:
		for _, tag := range items[:min(len(items), 20)] {
			tags = append(tags, searchTextLimit(tag, 320))
		}
	case []any:
		for _, item := range items[:min(len(items), 20)] {
			if tag, ok := item.(string); ok {
				tags = append(tags, searchTextLimit(tag, 320))
			}
		}
	}
	return tags
}

type searchCursor struct {
	Key    string `json:"key"`
	Cursor string `json:"cursor"`
	Source int    `json:"source"`
}

func (n Namespace) search(ctx context.Context, name, query, docType, cursor string, limit int) (blob.SearchPage, error) {
	query = strings.TrimSpace(query)
	docType = strings.TrimSpace(docType)
	if !utf8.ValidString(query) || !utf8.ValidString(docType) {
		return blob.SearchPage{}, fs.ErrInvalid
	}
	entry, err := n.lookup(name)
	if err != nil {
		return blob.SearchPage{}, err
	}
	type searchSource func(string, int) (blob.SearchPage, error)
	var sources []searchSource
	var roots []blob.SearchRoot
	var conversationPath, conversationID string
	if entry.attachment {
		conversationPath = entry.virtual
	} else {
		roots, err = n.searchRoots(ctx, entry)
		if err != nil {
			return blob.SearchPage{}, err
		}
		if n.ConversationFiles != nil && entry.virtual == "/" {
			conversationPath = blob.LibraryFileRoot
		}
	}
	if docType != "" {
		roots = slices.DeleteFunc(roots, func(root blob.SearchRoot) bool { return root.Scope != blob.Space })
		for i := range roots {
			roots[i].Type = docType
		}
	}
	if len(roots) > 0 {
		sources = append(sources, func(cursor string, limit int) (blob.SearchPage, error) {
			return n.Store.SearchNodes(ctx, n.Account, roots, query, cursor, limit)
		})
	}
	if docType == "" && conversationPath != "" && n.ConversationFiles != nil && n.ConversationFiles.Search != nil {
		if query == "" {
			return blob.SearchPage{}, fmt.Errorf("%w: provide query to search conversation attachments, type for indexed documents, or use clara__library__list without search filters to browse", fs.ErrInvalid)
		}
		conversationID = n.ConversationFiles.ConversationID
		sources = append(sources, func(cursor string, limit int) (blob.SearchPage, error) {
			return n.ConversationFiles.Search(ctx, conversationPath, query, cursor, limit)
		})
	}
	keys := []string{n.Account, n.storageRoot(), entry.virtual, conversationID, query}
	if docType != "" {
		keys = append(keys, docType)
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(keys, "\x00"))))
	position := searchCursor{Key: key}
	if cursor != "" {
		if len(cursor) > 32<<10 {
			return blob.SearchPage{}, fmt.Errorf("%w: cursor exceeds 32768 bytes", fs.ErrInvalid)
		}
		data, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(data, &position) != nil || position.Key != key || position.Source < 0 || position.Source >= len(sources) {
			return blob.SearchPage{}, fmt.Errorf("%w: use next_cursor from the same path, query and type", fs.ErrInvalid)
		}
	}
	var result blob.SearchPage
	for position.Source < len(sources) && len(result.Hits) < limit {
		page, err := sources[position.Source](position.Cursor, limit-len(result.Hits))
		if err != nil {
			return blob.SearchPage{}, err
		}
		result.Hits = append(result.Hits, page.Hits...)
		position.Cursor = page.NextCursor
		if position.Cursor != "" {
			break
		}
		position.Source++
	}
	if position.Source < len(sources) {
		data, err := json.Marshal(position)
		if err != nil {
			return blob.SearchPage{}, err
		}
		result.NextCursor = base64.RawURLEncoding.EncodeToString(data)
	}
	return result, nil
}

func (n Namespace) searchRoots(ctx context.Context, entry mountEntry) ([]blob.SearchRoot, error) {
	if entry.share != "" || entry.virtual == SharedRoot {
		roots, err := n.Store.SharedRoots(ctx, n.Account)
		if err != nil || entry.virtual == SharedRoot {
			return roots, err
		}
		for _, root := range roots {
			if pathIn(entry.virtual, root.Virtual) {
				root.Path = path.Join(root.Path, strings.TrimPrefix(entry.virtual, root.Virtual))
				root.Virtual = entry.virtual
				return []blob.SearchRoot{root}, nil
			}
		}
		return nil, fs.ErrNotExist
	}
	start := func(scope blob.Scope, physical, virtual string) blob.SearchRoot {
		return blob.SearchRoot{Account: n.Account, Scope: scope, Path: physical, Virtual: virtual}
	}
	if !entry.synthetic {
		return []blob.SearchRoot{start(entry.scope, entry.physical, entry.virtual)}, nil
	}
	roots := []blob.SearchRoot{start(blob.Space, path.Join("/", n.storageRoot()), MountRoot)}
	if n.hasAccountMounts() {
		for _, mount := range accountMounts {
			if n.allows(mount) {
				roots = append(roots, start(n.accountMountScope(mount), mount.path, mount.path))
			}
		}
		shares, err := n.Store.SharedRoots(ctx, n.Account)
		if err != nil {
			return nil, err
		}
		roots = append(roots, shares...)
	}
	return roots, nil
}
