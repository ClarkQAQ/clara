package knowledge

import (
	"context"
	"slices"

	ent "clara/ent/cloud"
	"clara/ent/cloud/file"
	"clara/internal/selected/storage/cloud"
)

type LibraryReference struct{ PageID, Title, Description string }

// Read the same authorized, indexed labels as the library without fetching
// the file's Markdown or opening an editor session.
func (s *Service) summaries(ctx context.Context, client *ent.Client, actor string, ids []string) (map[string]Page, error) {
	visible, err := s.Blobs.VisiblePages(ctx, client, actor)
	if err != nil {
		return nil, err
	}
	result := make(map[string]Page)
	for batch := range slices.Chunk(ids, 200) {
		nodes, err := client.File.Query().Where(visible, file.PublicIDIn(batch...)).
			Select(file.FieldPublicID, file.FieldLibraryName, file.FieldOkfHeader, file.FieldCreatedAt, file.FieldModifiedAt).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, node := range nodes {
			doc, err := blob.ParseEditorDocument(node.OkfHeader)
			if err != nil {
				return nil, err
			}
			page := documentLabels(doc.Fields, node.LibraryName, "page")
			page.ID, page.CreatedAt, page.UpdatedAt = node.PublicID, node.CreatedAt, node.ModifiedAt
			result[page.ID] = page
		}
	}
	return result, nil
}

func (s *Service) ResolveLibraryReferences(ctx context.Context, client *ent.Client, actor string, ids []string) ([]LibraryReference, error) {
	pages, err := s.summaries(ctx, client, actor, ids)
	if err != nil {
		return nil, err
	}
	result := make([]LibraryReference, 0, len(pages))
	for _, key := range ids {
		if page, ok := pages[key]; ok {
			result = append(result, LibraryReference{page.ID, page.Title, page.Description})
			delete(pages, key)
		}
	}
	return result, nil
}
