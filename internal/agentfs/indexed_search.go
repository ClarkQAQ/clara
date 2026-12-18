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

	"clara/internal/blob"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
)

type searchInput struct {
	Path   string `json:"path,omitempty" description:"An account search root. Omit to search all available account roots."`
	Query  string `json:"query" description:"A short keyword or phrase for file names, paths, and metadata."`
	Kind   string `json:"kind,omitempty" enum:"memory,skill,skill_pack,sticker,sticker_pack,space,page" description:"Restrict results to a library entry type. Memory selects long-term documents from the account index."`
	Cursor string `json:"cursor,omitempty" description:"The next_cursor from a result with the same root, query, and kind."`
}

type searchResultHit struct {
	Path        string   `json:"path"`
	Kind        string   `json:"kind"`
	EntryKind   string   `json:"entry_kind,omitempty"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Snippet     string   `json:"snippet,omitempty"`
}

func (f *fileTools) Search() tool.Tool {
	return f.describePaths(tool.Func(tool.Definition{Name: "search",
		Description: "Search account file names, paths, and metadata, including titles, descriptions and tags. File bodies are excluded. Use kind to find a specific library entry type. Results include entry_kind when available. Use read or stat on matching paths. A skill directory contains its SKILL.md. Continue with next_cursor.",
		Effects:     []tool.Effect{tool.EffectRead}, ParallelSafe: true}, f.storage.indexedSearch))
}

func (f Files) indexedSearch(ctx context.Context, in searchInput) (tool.Result, error) {
	if in.Path == "" {
		in.Path = "local://" + MountRoot
	}
	target, err := f.target(corefs.Path(in.Path))
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	if target.Scheme != "local" {
		return tool.ErrorResult("Search requires an account storage path. Use grep or glob for a device."), nil
	}
	page, err := f.namespace().search(ctx, target.Path, in.Query, in.Kind, in.Cursor, 12)
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	hits := make([]searchResultHit, 0, len(page.Hits))
	for _, hit := range page.Hits {
		kind := "file"
		if hit.Entry.Mode.IsDir() {
			kind = "directory"
		}
		title, _ := hit.Entry.Meta["title"].(string)
		if title == "" {
			title, _ = hit.Entry.Meta["name"].(string)
		}
		if title == "" {
			title = hit.Name
		}
		description, _ := hit.Entry.Meta["description"].(string)
		hits = append(hits, searchResultHit{
			Path: (Target{Scheme: "local", Path: hit.Entry.Path}).String(), Kind: kind, EntryKind: hit.EntryKind,
			Title: searchTextLimit(title, 240), Description: searchTextLimit(description, 600),
			Tags: searchTags(hit.Entry.Meta["tags"]), Snippet: searchTextLimit(hit.Snippet, 480),
		})
	}
	encoded, err := json.Marshal(struct {
		Hits       []searchResultHit `json:"hits"`
		NextCursor string            `json:"next_cursor,omitempty"`
	}{hits, page.NextCursor})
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

func (n Namespace) search(ctx context.Context, name, query, kind, cursor string, limit int) (blob.SearchPage, error) {
	query = strings.TrimSpace(query)
	if query == "" || len(query) > 512 || !utf8.ValidString(query) {
		return blob.SearchPage{}, fs.ErrInvalid
	}
	var scope blob.Scope
	switch kind {
	case "", "space", "page":
	case "memory":
		scope = blob.Index
	case "skill", "skill_pack":
		scope = blob.SkillPacks
	case "sticker", "sticker_pack":
		scope = blob.StickerPacks
	default:
		return blob.SearchPage{}, fs.ErrInvalid
	}
	entry, err := n.lookup(name)
	if err != nil {
		return blob.SearchPage{}, err
	}
	type searchSource func(string, int) (blob.SearchPage, error)
	var sources []searchSource
	var roots []blob.SearchRoot
	var wikiPath, conversationPath, conversationID string
	if entry.scope == blob.ConversationFiles {
		conversationPath = entry.virtual
	} else {
		roots, wikiPath, err = n.searchRoots(ctx, entry)
		if err != nil {
			return blob.SearchPage{}, err
		}
		if n.ConversationFiles != nil && (entry.virtual == "/" || entry.virtual == MountRoot) {
			conversationPath = blob.LibraryFileRoot
		}
	}
	if kind != "" {
		roots = slices.DeleteFunc(roots, func(root blob.SearchRoot) bool { return scope == "" || root.Scope != scope })
		for i := range roots {
			roots[i].Kind = kind
		}
	}
	if len(roots) > 0 {
		sources = append(sources, func(cursor string, limit int) (blob.SearchPage, error) {
			return n.Store.SearchNodes(ctx, n.Account, roots, query, cursor, limit)
		})
	}
	if kind == "" && conversationPath != "" && n.ConversationFiles != nil && n.ConversationFiles.Search != nil {
		conversationID = n.ConversationFiles.ConversationID
		sources = append(sources, func(cursor string, limit int) (blob.SearchPage, error) {
			return n.ConversationFiles.Search(ctx, conversationPath, query, cursor, limit)
		})
	}
	addWiki := func(wikiKind string, search func(context.Context, string, string, string, string, int) (blob.SearchPage, error)) {
		if wikiPath == "" || kind != "" && kind != wikiKind {
			return
		}
		sources = append(sources, func(cursor string, limit int) (blob.SearchPage, error) {
			result, err := search(ctx, n.Account, wikiPath, query, cursor, limit)
			for i := range result.Hits {
				result.Hits[i].Entry.Path = path.Join(WikiRoot, result.Hits[i].Entry.Path)
				result.Hits[i].EntryKind = wikiKind
			}
			return result, err
		})
	}
	if n.Wiki != nil {
		addWiki("page", n.Wiki.StorageSearch)
		addWiki("space", n.Wiki.StorageSearchSpaces)
	}
	keys := []string{n.Account, n.Root, entry.virtual, conversationID, query}
	if kind != "" {
		keys = append(keys, kind)
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(keys, "\x00"))))
	position := searchCursor{Key: key}
	if cursor != "" {
		if len(cursor) > 32<<10 {
			return blob.SearchPage{}, fs.ErrInvalid
		}
		data, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(data, &position) != nil || position.Key != key || position.Source < 0 || position.Source >= len(sources) {
			return blob.SearchPage{}, fs.ErrInvalid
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

func (n Namespace) searchRoots(ctx context.Context, entry mountEntry) ([]blob.SearchRoot, string, error) {
	if entry.wiki {
		return nil, entry.physical, nil
	}
	if entry.share != "" || entry.virtual == SharedRoot {
		roots, err := n.Store.SharedRoots(ctx, n.Account)
		if err != nil || entry.virtual == SharedRoot {
			return roots, "", err
		}
		for _, root := range roots {
			if pathIn(entry.virtual, root.Virtual) {
				root.Path = path.Join(root.Path, strings.TrimPrefix(entry.virtual, root.Virtual))
				root.Virtual = entry.virtual
				return []blob.SearchRoot{root}, "", nil
			}
		}
		return nil, "", fs.ErrNotExist
	}
	start := func(scope blob.Scope, physical, virtual string) blob.SearchRoot {
		return blob.SearchRoot{Account: n.Account, Scope: scope, Path: physical, Virtual: virtual}
	}
	if entry.virtual == ProjectInstructionsRoot {
		return []blob.SearchRoot{start(blob.ProjectInstructions, blob.ProjectInstructionsFile(n.ProjectID), ProjectInstructionsPath)}, "", nil
	}
	if !entry.synthetic {
		return []blob.SearchRoot{start(entry.scope, entry.physical, entry.virtual)}, "", nil
	}
	fileRoot := start(blob.Space, path.Join("/", n.Root), SpaceRoot)
	if n.Root != "" && n.ProjectID != "" {
		fileRoot = start(blob.Space, "/", AccountLibraryRoot)
	}
	roots := []blob.SearchRoot{fileRoot}
	if n.hasAccountMounts() {
		for _, mount := range accountMounts {
			if n.allows(mount) {
				roots = append(roots, start(n.accountMountScope(mount), path.Join("/", mount.file), mount.path))
			}
		}
		shares, err := n.Store.SharedRoots(ctx, n.Account)
		if err != nil {
			return nil, "", err
		}
		roots = append(roots, shares...)
	}
	if n.ProjectID != "" {
		roots = append(roots, start(blob.ProjectInstructions, blob.ProjectInstructionsFile(n.ProjectID), ProjectInstructionsPath))
	}
	if n.Wiki != nil {
		return roots, "/", nil
	}
	return roots, "", nil
}
