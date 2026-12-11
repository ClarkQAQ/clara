package server

import (
	"net/http"

	"clara/internal/db/ent/conversation"
)

func (s *Server) chatFileReferences(w http.ResponseWriter, r *http.Request, account string) {
	rows, err := s.Blobs.ChatFileConversations(r.Context(), account, r.URL.Query().Get("id"))
	if err != nil {
		s.libraryError(w, r, err)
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
	libraryJSON(w, http.StatusOK, map[string]any{"conversations": items})
}
