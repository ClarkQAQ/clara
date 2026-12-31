package chatapi

import (
	"net/http"

	"clara/ent/cloud/conversation"
	"clara/internal/selected/cloud/cloud/endpoint"
	"clara/internal/selected/storage/cloud/api"
)

func (s ChatAPI) ChatFileReferences(w http.ResponseWriter, r *http.Request, account string) {
	rows, err := s.Blobs.ChatFileConversations(r.Context(), account, r.URL.Query().Get("id"))
	if err != nil {
		storageapi.StorageAPI{Context: s.Context}.LibraryError(w, r, err)
		return
	}
	type item struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Clara bool   `json:"clara"`
	}
	items := make([]item, 0, len(rows))
	for _, row := range rows {
		items = append(items, item{row.ID, row.Title, row.Kind == conversation.KindClara})
	}
	endpoint.WriteJSON(w, http.StatusOK, map[string]any{"conversations": items})
}
