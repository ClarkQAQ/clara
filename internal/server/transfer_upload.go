package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strings"

	"clara/internal/apipath"
	"clara/internal/apperror"
	"clara/internal/blob"
)

type transferUploadIntent struct {
	Target    transferTarget `json:"target"`
	Overwrite bool           `json:"overwrite,omitempty"`
	Revision  string         `json:"revision,omitempty"`
}

type transferUploadPlan struct {
	Mode      string            `json:"mode"`
	URL       string            `json:"url"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers"`
	UploadID  string            `json:"uploadId,omitempty"`
	ExpiresAt int64             `json:"expiresAt,omitempty"`
}

var errUploadRevisionRequired = errors.New("upload requires the current revision")

func (s *Server) prepareTransferUpload(w http.ResponseWriter, r *http.Request, account string) {
	var req struct {
		transferUploadIntent
		Size     *int64 `json:"size"`
		KindHint string `json:"kindHint,omitempty"`
	}
	if err := decodeTransferJSON(r, &req, false); err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	if req.Size == nil || *req.Size < 0 {
		s.transferUploadError(w, r, fs.ErrInvalid)
		return
	}
	ctx := r.Context()
	resolved, err := s.resolveTransferTarget(ctx, account, req.Target)
	if err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	if *req.Size > resolved.limit {
		// Hints only refine diagnostics after a rejection. Actual bytes determine admission.
		var reason error = blob.ErrTreeLimit
		if req.Target.Kind != "pack_zip" {
			kind, limit := "file", resolved.limit
			if n := s.Blobs.Limits().FileLimit(req.KindHint); n > 0 && n <= limit {
				kind, limit = req.KindHint, n
			}
			reason = &blob.FileSizeError{Kind: kind, Limit: limit}
		}
		s.transferUploadError(w, r, reason)
		return
	}
	plan, err := req.relayPlan(resolved.name)
	if err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	if s.Blobs.UploadMode() == "presigned" && r.Header.Get(apipath.TransferModeHeader) != "relay" {
		intent, err := json.Marshal(req.transferUploadIntent)
		if err != nil {
			s.transferUploadError(w, r, err)
			return
		}
		grant, err := s.Blobs.BeginUpload(ctx, account, string(intent), *req.Size)
		if err != nil {
			s.transferUploadError(w, r, err)
			return
		}
		plan = transferUploadPlan{
			Mode: "presigned", URL: grant.URL, Method: http.MethodPut,
			UploadID: grant.ID, ExpiresAt: grant.ExpiresAt.UnixMilli(),
			Headers: make(map[string]string, len(grant.Headers)),
		}
		for name, values := range grant.Headers {
			plan.Headers[name] = strings.Join(values, ",")
		}
	}
	libraryJSON(w, http.StatusOK, plan)
}

func (i transferUploadIntent) relayPlan(name string) (transferUploadPlan, error) {
	plan := transferUploadPlan{Mode: "relay", Method: http.MethodPut, Headers: map[string]string{}}
	var route string
	params := make(url.Values)
	switch i.Target.Kind {
	case "file":
		route = "/files"
		params.Set("path", name)
	case "conversation_upload":
		if i.Overwrite || i.Revision != "" {
			return transferUploadPlan{}, fs.ErrInvalid
		}
		route = "/transfers/conversation-upload"
		params.Set("path", name)
	case "instructions":
		route = "/library/instructions"
	case "resident_instructions":
		route = "/library/resident-instructions"
	case "project_instructions":
		route = "/library/project-instructions"
		params.Set("project", i.Target.Project)
	case "memory":
		route = "/library/memory"
	case "index":
		route = "/library/index/file"
		params.Set("path", name)
	case "pack_zip":
		route = "/library/packs/" + i.Target.EntryID + "/zip"
		plan.Method = http.MethodPost
		params.Set("name", i.Target.Name)
		if i.Revision != "" {
			params.Set("revision", i.Revision)
		}
	case "pack_sticker":
		route = "/library/packs/" + i.Target.EntryID + "/file"
		params.Set("path", name)
	default:
		return transferUploadPlan{}, fs.ErrPermission
	}
	if i.Overwrite && (i.Target.Kind == "file" || i.Target.Kind == "index" || i.Target.Kind == "pack_sticker") {
		params.Set("overwrite", "1")
	}
	revision, err := i.expectedRevision()
	if err != nil {
		return transferUploadPlan{}, err
	}
	if revision != "" {
		plan.Headers["If-Match"] = i.Revision
	}
	plan.URL = (&url.URL{Path: apipath.Prefix + route, RawQuery: params.Encode()}).String()
	return plan, nil
}

func (i transferUploadIntent) expectedRevision() (string, error) {
	switch i.Target.Kind {
	case "file":
		if i.Revision != "" {
			if !i.Overwrite {
				return "", fs.ErrInvalid
			}
			return parseLibraryRevision(i.Revision)
		}
	case "index", "pack_sticker":
		if !i.Overwrite {
			if i.Target.Kind == "pack_sticker" && i.Revision != "" {
				return "", fs.ErrInvalid
			}
			return "", nil
		}
		if i.Revision == "" {
			return "", errUploadRevisionRequired
		}
		return parseLibraryRevision(i.Revision)
	case "instructions", "resident_instructions", "memory", "project_instructions":
		if i.Revision != "" {
			return parseLibraryRevision(i.Revision)
		}
	}
	return "", nil
}

func (s *Server) completeTransferUpload(w http.ResponseWriter, r *http.Request, account string) {
	var req struct {
		Revision *string `json:"revision"`
	}
	if err := decodeTransferJSON(r, &req, true); err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	ctx := r.Context()
	session, reader, err := s.Blobs.OpenUpload(ctx, account, r.PathValue("id"))
	if err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	if reader != nil {
		defer reader.Close()
	}
	var intent transferUploadIntent
	if err := json.Unmarshal([]byte(session.Target), &intent); err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	if session.Completed {
		if intent.Target.Kind == "sticker" || intent.Target.Kind == "skills_zip" {
			s.transferUploadError(w, r, fs.ErrNotExist)
			return
		}
		s.transferCompleted(w, r, account, intent.Target, session.Revision)
		return
	}
	if req.Revision != nil {
		if intent.Target.Kind != "pack_zip" && *req.Revision != intent.Revision {
			s.transferUploadError(w, r, fs.ErrInvalid)
			return
		}
		intent.Revision = *req.Revision
	}
	resolved, err := s.resolveTransferTarget(ctx, account, intent.Target)
	if err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	if session.Size < 0 || session.Size > resolved.limit && (intent.Target.Kind == "pack_zip" || intent.Target.Kind == "pack_sticker") {
		s.transferUploadError(w, r, blob.ErrTreeLimit)
		return
	}
	revision, err := s.Blobs.CompleteUpload(ctx, session, func(ctx context.Context) (string, error) {
		return s.applyTransferUpload(ctx, account, intent, resolved, session.Size, reader)
	})
	if err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	s.transferCompleted(w, r, account, intent.Target, revision)
}

func (s *Server) applyTransferUpload(ctx context.Context, account string, intent transferUploadIntent, resolved resolvedTransfer, size int64, reader io.Reader) (string, error) {
	if reader == nil {
		return "", fs.ErrNotExist
	}
	revision, err := intent.expectedRevision()
	if err != nil {
		return "", err
	}
	parents, overwrite := false, intent.Overwrite
	switch intent.Target.Kind {
	case "file":
		parents = true
	case "conversation_upload":
		if intent.Overwrite || intent.Revision != "" {
			return "", fs.ErrInvalid
		}
		_, revision, err := s.Blobs.CreateChatUpload(ctx, account, path.Base(path.Dir(resolved.name)), path.Base(resolved.name), reader)
		return revision, err
	case "instructions", "resident_instructions", "project_instructions", "memory":
		overwrite = true
	case "pack_zip", "pack_sticker":
		staged, err := blob.StageContent(ctx, reader, size)
		if err != nil {
			return "", err
		}
		defer staged.Close()
		if staged.Size != size {
			return "", fs.ErrInvalid
		}
		return s.applyPackUpload(ctx, account, intent, staged)
	default:
		return "", fs.ErrPermission
	}
	return resolved.store.WriteStream(ctx, account, resolved.name, reader, 0600, parents, overwrite, revision)
}

func (s *Server) conversationUpload(w http.ResponseWriter, r *http.Request, account string) {
	name := r.URL.Query().Get("path")
	if r.Method == http.MethodDelete && blob.ChatFileID(name) != "" {
		if err := s.Blobs.DiscardChatUpload(r.Context(), account, name); err != nil {
			s.transferUploadError(w, r, err)
			return
		}
		writeTransferUploadComplete(w, "")
		return
	}
	if !blob.IsConversationUploadPath(name) || r.Method != http.MethodPut {
		s.transferUploadError(w, r, fs.ErrInvalid)
		return
	}
	item, revision, err := s.Blobs.CreateChatUpload(r.Context(), account, path.Base(path.Dir(name)), path.Base(name), r.Body)
	if err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%s"`, revision))
	libraryJSON(w, http.StatusOK, item)
}

func (s *Server) transferCompleted(w http.ResponseWriter, r *http.Request, account string, target transferTarget, revision string) {
	if target.Kind != "conversation_upload" {
		writeTransferUploadComplete(w, revision)
		return
	}
	item, err := s.Blobs.UploadedChatFile(r.Context(), account, path.Base(path.Dir(target.Path)))
	if err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%s"`, revision))
	libraryJSON(w, http.StatusOK, item)
}

func writeTransferUploadComplete(w http.ResponseWriter, revision string) {
	if revision != "" {
		w.Header().Set("ETag", fmt.Sprintf(`"%s"`, revision))
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) transferUploadError(w http.ResponseWriter, r *http.Request, err error) {
	var conflicts skillConflicts
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &conflicts):
		libraryJSON(w, http.StatusConflict, conflicts)
	case errors.As(err, &tooLarge):
		apperror.WriteHTTP(w, http.StatusRequestEntityTooLarge, "payload_too_large", "The request exceeds the size limit")
	case errors.Is(err, blob.ErrInvalidSticker):
		apperror.WriteHTTP(w, http.StatusUnsupportedMediaType, "invalid_image", "Upload a valid PNG, JPEG, GIF, or WebP image")
	case errors.Is(err, errUploadRevisionRequired):
		apperror.WriteHTTP(w, http.StatusPreconditionRequired, "document_revision_required", "Reload the document before saving")
	case errors.Is(err, blob.ErrVersionConflict):
		apperror.WriteHTTP(w, http.StatusPreconditionFailed, "document_conflict", "The document has changed. Reload it before saving")
	default:
		s.libraryError(w, r, err)
	}
}

func decodeTransferJSON(r *http.Request, value any, allowEmpty bool) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		if errors.Is(err, io.EOF) && allowEmpty {
			return nil
		}
		return fs.ErrInvalid
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF {
		return fs.ErrInvalid
	}
	return nil
}
