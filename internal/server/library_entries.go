package server

import (
	"context"
	"io/fs"
	"net/http"
	"path"
	"strconv"

	"clara/internal/blob"
	"clara/internal/knowledge"
)

func (s *Server) libraryEntries(w http.ResponseWriter, r *http.Request, actor string) {
	q := r.URL.Query()
	var limit int
	if raw := q.Get("limit"); raw != "" {
		var err error
		if limit, err = strconv.Atoi(raw); err != nil || limit < 1 {
			s.libraryError(w, r, fs.ErrInvalid)
			return
		}
	}
	res, err := s.Blobs.LibraryListPage(r.Context(), actor, blob.LibraryFilter{
		FoldersOnly: q.Get("onlyFolders") == "1", AttachmentsOnly: q.Get("onlyAttachments") == "1",
		ParentID: q.Get("parentId"), Kind: q.Get("kind"), Category: q.Get("category"),
		Query: q.Get("q"), Owner: q.Get("owner"), Source: q.Get("source"), View: q.Get("view"),
		Sort: q.Get("sort"), Cursor: q.Get("cursor"),
	}, limit)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	libraryJSON(w, 200, res)
}

func (s *Server) libraryMove(w http.ResponseWriter, r *http.Request, actor string) {
	var input struct {
		IDs      []string `json:"ids"`
		ParentID string   `json:"parentId"`
	}
	if err := decodeTransferJSON(r, &input, false); err != nil {
		s.libraryError(w, r, err)
		return
	}
	if err := s.Blobs.MoveLibraryNodes(r.Context(), actor, input.IDs, input.ParentID); err != nil {
		s.libraryError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type libraryNodeInput struct {
	Name     *string `json:"name"`
	Kind     string  `json:"kind"`
	Action   string  `json:"action"`
	ParentID *string `json:"parentId"`
}

func (s *Server) createLibraryEntry(ctx context.Context, actor string, input libraryNodeInput) (blob.LibraryEntry, error) {
	if input.Name == nil {
		return blob.LibraryEntry{}, fs.ErrInvalid
	}
	name := *input.Name
	parent := "root"
	if input.ParentID != nil {
		parent = *input.ParentID
	}
	if input.Kind == "page" {
		page, err := s.Knowledge.CreatePage(ctx, actor, knowledge.CreatePageInput{ParentID: parent, Title: name})
		if err != nil {
			return blob.LibraryEntry{}, err
		}
		return s.Blobs.LibraryEntry(ctx, actor, page.ID)
	}
	return s.Blobs.CreateLibraryNode(ctx, actor, input.Kind, name, parent)
}

func (s *Server) libraryEntry(w http.ResponseWriter, r *http.Request, actor string) {
	q := r.URL.Query()
	ctx := r.Context()
	id := q.Get("id")
	var result blob.LibraryEntry
	var err error
	status := http.StatusOK
	switch r.Method {
	case http.MethodGet:
		result, err = s.Blobs.LocateLibraryEntry(ctx, actor, blob.LibraryLocator{ID: id, Path: q.Get("path"), ShareID: q.Get("shareId"), RelativePath: q.Get("relativePath"), PageID: q.Get("pageId")})
		if err == nil && q.Get("actions") == "1" {
			err = s.Blobs.LibraryActions(ctx, actor, &result)
		}
	case http.MethodPost, http.MethodPatch:
		var input libraryNodeInput
		if err := decodeTransferJSON(r, &input, false); err != nil {
			s.transferUploadError(w, r, err)
			return
		}
		if r.Method == http.MethodPost {
			if input.Action == "copy" && input.Name != nil && input.ParentID != nil {
				result, err = s.Blobs.CopyLibraryNode(ctx, actor, id, *input.ParentID, *input.Name)
			} else if input.Action != "" {
				err = fs.ErrInvalid
			} else {
				result, err = s.createLibraryEntry(ctx, actor, input)
			}
			status = http.StatusCreated
		} else {
			result, err = s.Blobs.UpdateLibraryNode(ctx, actor, id, input.Name, input.ParentID)
		}
	case http.MethodDelete:
		err = s.Blobs.RemoveLibraryNode(ctx, actor, id)
		status = http.StatusNoContent
	default:
		libraryMethod(w, "GET, POST, PATCH, DELETE")
		return
	}
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	libraryJSON(w, status, result)
}
func (s *Server) libraryBytes(w http.ResponseWriter, r *http.Request, actor string) {
	var content blob.DownloadContent
	var err error
	q := r.URL.Query()
	if r.Method == http.MethodPut {
		match, err := parseLibraryRevision(r.Header.Get("If-Match"))
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		revision, err := s.Blobs.WriteLibraryContent(r.Context(), actor, q.Get("id"), match, r.Body)
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		w.Header().Set("ETag", `"`+revision+`"`)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if q.Has("path") {
		content, err = s.Blobs.SkillMemberContent(r.Context(), actor, q.Get("id"), q.Get("path"))
	} else {
		content, err = s.Blobs.LibraryContent(r.Context(), actor, q.Get("id"))
	}
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	if q.Get("download") == "1" {
		s.serveTransferContent(w, r, content, "application/octet-stream", attachmentDisposition("", path.Base(content.Path)))
		return
	}
	media, err := s.detectPreviewType(r.Context(), content)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	s.servePreviewContent(w, r, content, media)
}
func (s *Server) libraryFavorite(w http.ResponseWriter, r *http.Request, actor string) {
	var input struct {
		Favorite *bool `json:"favorite"`
	}
	if err := decodeTransferJSON(r, &input, false); err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	if input.Favorite == nil {
		s.libraryError(w, r, fs.ErrInvalid)
		return
	}
	err := s.Blobs.SetLibraryFavorite(r.Context(), actor, r.URL.Query().Get("id"), *input.Favorite)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	w.WriteHeader(204)
}
func (s *Server) libraryNotifications(w http.ResponseWriter, r *http.Request, actor string) {
	out, err := s.Blobs.LibraryNotifications(r.Context(), actor, r.Method == http.MethodPost)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	libraryJSON(w, 200, map[string]any{"entries": out})
}
func (s *Server) librarySkill(w http.ResponseWriter, r *http.Request, actor string) {
	ctx := r.Context()
	q := r.URL.Query()
	id := q.Get("id")
	var res any
	var err error
	status := http.StatusOK
	switch r.Method {
	case http.MethodGet:
		res, err = s.Blobs.GetLibrarySkill(ctx, actor, id)
	case http.MethodPut:
		var edit blob.SkillEdit
		if err := decodeTransferJSON(r, &edit, false); err != nil {
			s.libraryError(w, r, err)
			return
		}
		res, err = s.Blobs.SaveLibrarySkill(ctx, actor, id, edit)
	case http.MethodPost:
		var input struct {
			Name        string `json:"name"`
			DraftID     string `json:"draftId"`
			Description string `json:"description"`
			Body        string `json:"body"`
		}
		if err := decodeTransferJSON(r, &input, false); err != nil {
			s.transferUploadError(w, r, err)
			return
		}
		if input.DraftID == "" && input.Body == "" && input.Description == "" {
			res, err = s.Blobs.CreateLibrarySkill(ctx, actor, q.Get("parentId"), input.Name)
		} else {
			res, err = s.Blobs.CreateWorkflowSkill(ctx, actor, q.Get("parentId"), input.DraftID, input.Name, input.Description, input.Body)
		}
		status = 201
	default:
		libraryMethod(w, "GET, POST, PUT")
		return
	}
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	libraryJSON(w, status, res)
}

func (s *Server) libraryGridPreviews(w http.ResponseWriter, r *http.Request, actor string) {
	var in struct {
		IDs      []string `json:"ids"`
		TrashIDs []string `json:"trashIds"`
	}
	if err := decodeTransferJSON(r, &in, false); err != nil {
		s.libraryError(w, r, err)
		return
	}
	result, err := s.Blobs.GridPreviews(r.Context(), actor, in.IDs, in.TrashIDs)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	libraryJSON(w, http.StatusOK, result)
}

func (s *Server) libraryThumbnail(w http.ResponseWriter, r *http.Request, actor string) {
	q := r.URL.Query()
	image, err := s.Blobs.GridThumbnail(r.Context(), actor, q.Get("id"), q.Get("trashId"))
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", image.MIME)
	w.Header().Set("Content-Length", strconv.Itoa(len(image.Data)))
	_, _ = w.Write(image.Data)
}
