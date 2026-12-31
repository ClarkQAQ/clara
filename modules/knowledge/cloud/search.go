package knowledge

import (
	"context"
	"io/fs"
	"strings"
	"unicode/utf8"

	ent "clara/ent/cloud"
	"clara/internal/selected/storage/cloud"
)

type Reference struct{ PageID string }

type SearchHit struct {
	Page    Page
	Snippet string
}

type SearchResult struct {
	Hits       []SearchHit
	NextCursor string
}

func (s *Service) Search(ctx context.Context, actor string, scope []Reference, query, cursor string, limit int) (SearchResult, error) {
	var result SearchResult
	if actor == "" || len(query) > s.Blobs.Limits().SearchBytes || !utf8.ValidString(query) || limit < 0 || limit > 50 {
		return result, fs.ErrInvalid
	}
	query = strings.TrimSpace(query)
	if query == "" {
		if cursor != "" {
			return result, fs.ErrInvalid
		}
		return result, nil
	}
	if limit == 0 {
		limit = 20
	}
	selected := make(map[string]bool, len(scope))
	for _, ref := range scope {
		if !blob.ValidFileID(ref.PageID) {
			return result, fs.ErrInvalid
		}
		selected[ref.PageID] = true
	}
	for {
		list, err := s.Blobs.LibraryListPage(ctx, actor, blob.LibraryFilter{Category: "pages", Query: query, Cursor: cursor}, limit-len(result.Hits))
		if err != nil {
			return SearchResult{}, err
		}
		ids := make([]string, 0, len(list.Entries))
		for _, node := range list.Entries {
			if len(selected) == 0 || selected[node.ID] {
				ids = append(ids, node.ID)
			}
		}
		if len(ids) > 0 {
			err := s.DB.Read(ctx, func(tx *ent.Tx) error {
				pages, err := s.summaries(ctx, tx.Client(), actor, ids)
				if err != nil {
					return err
				}
				for _, node := range list.Entries {
					if page, ok := pages[node.ID]; ok {
						page.ParentID, page.Role = node.ParentID, node.Role
						result.Hits = append(result.Hits, SearchHit{Page: page, Snippet: page.Description})
					}
				}
				return nil
			})
			if err != nil {
				return SearchResult{}, err
			}
		}
		cursor = list.NextCursor
		if len(result.Hits) == limit || cursor == "" {
			result.NextCursor = cursor
			return result, nil
		}
	}
}
