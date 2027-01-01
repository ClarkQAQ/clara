package storageapi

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
	"clara/internal/selected/cloud/cloud/endpoint"
	blob "clara/internal/selected/storage/cloud"
)

type StorageAPI struct{ *endpoint.Context }

type transferUploadIntent struct {
	Target    TransferTarget `json:"target"`
	Overwrite bool           `json:"overwrite,omitempty"`
	Revision  string         `json:"revision,omitempty"`
}

type TransferUploadPlan struct {
	IdleTimeoutMS int64             `json:"idleTimeoutMs"`
	Mode          string            `json:"mode"`
	URL           string            `json:"url"`
	Method        string            `json:"method"`
	Headers       map[string]string `json:"headers"`
	UploadID      string            `json:"uploadId,omitempty"`
	ExpiresAt     int64             `json:"expiresAt,omitempty"`
}

func (s StorageAPI) PrepareTransferUpload(w http.ResponseWriter, r *http.Request, account string) {
	var req struct {
		transferUploadIntent
		Size     *int64 `json:"size"`
		KindHint string `json:"kindHint,omitempty"`
	}
	if err := decodeTransferJSON(r, &req, false); err != nil {
		s.TransferUploadError(w, r, err)
		return
	}
	if req.Size == nil || *req.Size < 0 {
		s.TransferUploadError(w, r, fs.ErrInvalid)
		return
	}
	ctx := r.Context()
	resolved, err := s.resolveTransferTarget(ctx, account, req.Target)
	if err != nil {
		s.TransferUploadError(w, r, err)
		return
	}
	if *req.Size > resolved.limit {
		// Hints only refine diagnostics after a rejection. Actual bytes determine admission.
		kind, limit := "file", resolved.limit
		if n := s.Blobs.Limits().FileLimit(req.KindHint); n > 0 && n <= limit {
			kind, limit = req.KindHint, n
		}
		s.TransferUploadError(w, r, &blob.FileSizeError{Kind: kind, Limit: limit})
		return
	}
	plan, err := req.relayPlan(resolved.name)
	if err != nil {
		s.TransferUploadError(w, r, err)
		return
	}
	if s.Blobs.UploadMode() == "presigned" && r.Header.Get(apipath.TransferModeHeader) != "relay" {
		intent, err := json.Marshal(req.transferUploadIntent)
		if err != nil {
			s.TransferUploadError(w, r, err)
			return
		}
		grant, err := s.Blobs.BeginUpload(ctx, account, string(intent), *req.Size)
		if err != nil {
			s.TransferUploadError(w, r, err)
			return
		}
		plan = TransferUploadPlan{
			Mode: "presigned", URL: grant.URL, Method: http.MethodPut,
			UploadID: grant.ID, ExpiresAt: grant.ExpiresAt.UnixMilli(),
			Headers: make(map[string]string, len(grant.Headers)),
		}
		for name, values := range grant.Headers {
			plan.Headers[name] = strings.Join(values, ",")
		}
	}
	plan.IdleTimeoutMS = s.Blobs.Limits().UploadIdleMilliseconds()
	endpoint.WriteJSON(w, http.StatusOK, plan)
}

func (i transferUploadIntent) relayPlan(name string) (TransferUploadPlan, error) {
	plan := TransferUploadPlan{Mode: "relay", Method: http.MethodPut, Headers: map[string]string{}}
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
			return TransferUploadPlan{}, fs.ErrInvalid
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
		return TransferUploadPlan{}, fs.ErrPermission
	}
	if i.Overwrite && (i.Target.Kind == "file" || i.Target.Kind == "shared") {
		params.Set("overwrite", "1")
	}
	revision, err := i.expectedRevision()
	if err != nil {
		return TransferUploadPlan{}, err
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
			return ParseLibraryRevision(i.Revision)
		}
	case "instructions", "resident_instructions", "memory", "project_instructions":
		if i.Revision != "" {
			return ParseLibraryRevision(i.Revision)
		}
	}
	return "", nil
}

type heartbeatPolicy func(*http.Request) bool

func (allow heartbeatPolicy) accepts(r *http.Request) bool {
	return allow != nil && (r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0) && allow(r)
}

func (s StorageAPI) TransferUploadProgress(w http.ResponseWriter, r *http.Request, account string) {
	var req struct {
		Bytes *int64 `json:"bytes"`
	}
	var err error
	if legacyHeartbeat.accepts(r) {
		err = s.Blobs.RenewUpload(r.Context(), account, r.PathValue("id"))
	} else if decodeTransferJSON(r, &req, false) != nil || req.Bytes == nil {
		err = fs.ErrInvalid
	} else {
		err = s.Blobs.ReportUploadProgress(r.Context(), account, r.PathValue("id"), *req.Bytes)
	}
	if err != nil {
		s.TransferUploadError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// A read-only status probe recovers the original result after a lost response.
// It never publishes the staged bytes or renews abandoned transfers.
func (s StorageAPI) TransferUploadStatus(w http.ResponseWriter, r *http.Request, account string) {
	session, err := s.Blobs.UploadStatus(r.Context(), account, r.PathValue("id"))
	if err != nil {
		s.TransferUploadError(w, r, err)
		return
	}
	var intent transferUploadIntent
	if err := json.Unmarshal([]byte(session.Target), &intent); err != nil {
		s.TransferUploadError(w, r, err)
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
	endpoint.WriteJSON(w, http.StatusAccepted, map[string]int64{"progressBytes": session.Progress, "size": session.Size})
}

func (s StorageAPI) CompleteTransferUpload(w http.ResponseWriter, r *http.Request, account string) {
	var req struct {
		Revision *string `json:"revision"`
	}
	if err := decodeTransferJSON(r, &req, true); err != nil {
		s.TransferUploadError(w, r, err)
		return
	}
	ctx := r.Context()
	session, reader, err := s.Blobs.OpenUpload(ctx, account, r.PathValue("id"))
	if err != nil {
		s.TransferUploadError(w, r, err)
		return
	}
	if reader != nil {
		defer reader.Close()
	}
	var intent transferUploadIntent
	if err := json.Unmarshal([]byte(session.Target), &intent); err != nil {
		s.TransferUploadError(w, r, err)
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
			s.TransferUploadError(w, r, fs.ErrInvalid)
			return
		}
		intent.Revision = *req.Revision
	}
	resolved, err := s.resolveTransferTarget(ctx, account, intent.Target)
	if err != nil {
		s.TransferUploadError(w, r, err)
		return
	}
	if session.Size < 0 {
		s.TransferUploadError(w, r, blob.ErrTreeLimit)
		return
	}
	revision, err := s.Blobs.CompleteUpload(ctx, session, func(ctx context.Context) (string, error) {
		return s.applyTransferUpload(ctx, account, intent, resolved, session.Size, reader)
	})
	if err != nil {
		s.TransferUploadError(w, r, err)
		return
	}
	s.transferCompleted(w, r, account, intent.Target, revision)
}

func (s StorageAPI) applyTransferUpload(ctx context.Context, account string, intent transferUploadIntent, resolved resolvedTransfer, size int64, reader io.Reader) (string, error) {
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

func (s StorageAPI) ConversationUpload(w http.ResponseWriter, r *http.Request, account string) {
	name := r.URL.Query().Get("path")
	if r.Method == http.MethodDelete && blob.ChatFileID(name) != "" {
		if err := s.Blobs.DiscardChatUpload(r.Context(), account, name); err != nil {
			s.TransferUploadError(w, r, err)
			return
		}
		WriteTransferUploadComplete(w, "")
		return
	}
	if !blob.IsConversationUploadPath(name) || r.Method != http.MethodPut {
		s.TransferUploadError(w, r, fs.ErrInvalid)
		return
	}
	r = s.UploadRequest(w, r)
	item, revision, err := s.Blobs.CreateChatUpload(r.Context(), account, path.Base(path.Dir(name)), path.Base(name), r.Body)
	if err != nil {
		s.TransferUploadError(w, r, err)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%s"`, revision))
	endpoint.WriteJSON(w, http.StatusOK, item)
}

func (s StorageAPI) transferCompleted(w http.ResponseWriter, r *http.Request, account string, target TransferTarget, revision string) {
	if target.Kind != "conversation_upload" {
		WriteTransferUploadComplete(w, revision)
		return
	}
	item, err := s.Blobs.UploadedChatFile(r.Context(), account, path.Base(path.Dir(target.Path)))
	if err != nil {
		s.TransferUploadError(w, r, err)
		return
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%s"`, revision))
	endpoint.WriteJSON(w, http.StatusOK, item)
}

func WriteTransferUploadComplete(w http.ResponseWriter, revision string) {
	if revision != "" {
		w.Header().Set("ETag", fmt.Sprintf(`"%s"`, revision))
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s StorageAPI) TransferUploadError(w http.ResponseWriter, r *http.Request, err error) {

	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		apperror.WriteHTTP(w, http.StatusRequestEntityTooLarge, "payload_too_large", "The request exceeds the size limit")
	case errors.Is(err, blob.ErrVersionConflict):
		apperror.WriteHTTP(w, http.StatusPreconditionFailed, "document_conflict", "The document has changed. Reload it before saving")
	default:
		s.LibraryError(w, r, err)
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
