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
		{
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
	case "shared":
		route = "/storage/shared/" + i.Target.EntryID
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
	default:
		return transferUploadPlan{}, fs.ErrPermission
	}
	if i.Overwrite && (i.Target.Kind == "file" || i.Target.Kind == "shared") {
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
	case "file", "shared":
		if i.Revision != "" {
			if !i.Overwrite {
				return "", fs.ErrInvalid
			}
			return parseLibraryRevision(i.Revision)
		}
	case "instructions", "resident_instructions", "memory", "project_instructions":
		if i.Revision != "" {
			return parseLibraryRevision(i.Revision)
		}
	}
	return "", nil
}

func (s *Server) transferUploadProgress(w http.ResponseWriter, r *http.Request, account string) {
	var req struct {
		Bytes *int64 `json:"bytes"`
	}
	if err := decodeTransferJSON(r, &req, false); err != nil || req.Bytes == nil {
		s.transferUploadError(w, r, fs.ErrInvalid)
		return
	}
	if err := s.Blobs.ReportUploadProgress(r.Context(), account, r.PathValue("id"), *req.Bytes); err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// A read-only status probe recovers the original result after a lost response.
// It never publishes the staged bytes or renews abandoned transfers.
func (s *Server) transferUploadStatus(w http.ResponseWriter, r *http.Request, account string) {
	session, err := s.Blobs.UploadStatus(r.Context(), account, r.PathValue("id"))
	if err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	var intent transferUploadIntent
	if err := json.Unmarshal([]byte(session.Target), &intent); err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	if _, err := s.resolveTransferTarget(r.Context(), account, intent.Target); err != nil {
		http.NotFound(w, r)
		return
	}
	if session.Completed {
		s.transferCompleted(w, r, account, intent.Target, session.Revision)
		return
	}
	libraryJSON(w, http.StatusAccepted, map[string]int64{"progressBytes": session.Progress, "size": session.Size})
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
		if _, err := s.resolveTransferTarget(ctx, account, intent.Target); err != nil {
			http.NotFound(w, r)
			return
		}
		s.transferCompleted(w, r, account, intent.Target, session.Revision)
		return
	}
	if req.Revision != nil {
		if *req.Revision != intent.Revision {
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
	if session.Size < 0 {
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
	case "shared":
		return s.Blobs.SharedWriteStream(ctx, account, intent.Target.EntryID, resolved.name, reader, 0600, false, intent.Overwrite, revision)
	case "conversation_upload":
		if intent.Overwrite || intent.Revision != "" {
			return "", fs.ErrInvalid
		}
		_, revision, err := s.Blobs.CreateChatUpload(ctx, account, path.Base(path.Dir(resolved.name)), path.Base(resolved.name), reader)
		return revision, err
	case "instructions", "resident_instructions", "project_instructions", "memory":
		overwrite = true
	default:
		return "", fs.ErrPermission
	}
	if intent.Target.Kind == "project_instructions" {
		ctx = blob.WithProjectInstructions(ctx, intent.Target.Project, resolved.name)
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

	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		apperror.WriteHTTP(w, http.StatusRequestEntityTooLarge, "payload_too_large", "The request exceeds the size limit")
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
