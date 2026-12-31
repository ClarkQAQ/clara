package storageapi

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"path"

	"clara/internal/apperror"
	"clara/internal/selected/cloud/cloud/endpoint"
	blob "clara/internal/selected/storage/cloud"
	"connectrpc.com/connect"
	"github.com/labstack/echo/v5"
)

func (s StorageAPI) StorageRPCError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if canceled := ctx.Err(); canceled != nil {
		return canceled
	}
	if errors.Is(err, blob.ErrVersionConflict) {
		return endpoint.PublicConnectError(connect.CodeAborted, "file_conflict", "The content has changed. Reload it and try again")
	}
	if _, ok := errors.AsType[*connect.Error](err); ok {
		return err
	}
	return s.RPCError(ctx, err)
}

func (s StorageAPI) SharedStorageFile(c *echo.Context) error {
	id := c.Param("id")
	s.LibraryAuth(func(w http.ResponseWriter, r *http.Request, actor string) {
		ctx := r.Context()
		args := r.URL.Query()
		name := cmp.Or(args.Get("path"), "/")
		var err error
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			content, err := s.Blobs.SharedDownloadMetadata(ctx, actor, id, name)
			if err != nil {
				s.LibraryError(w, r, err)
				return
			}
			s.ServeTransferContent(w, r, content, "application/octet-stream", attachmentDisposition("", path.Base(content.Path)))
			return
		case http.MethodPut:
			var revision string
			if value := r.Header.Get("If-Match"); value != "" {
				revision, err = ParseLibraryRevision(value)
				if err != nil {
					s.LibraryError(w, r, err)
					return
				}
			}
			r = s.UploadRequest(w, r)
			revision, err = s.Blobs.SharedWriteStream(r.Context(), actor, id, name, r.Body, 0600, false, revision != "" || args.Get("overwrite") == "1", revision)
			if err == nil {
				w.Header().Set("ETag", `"`+revision+`"`)
			}
		case http.MethodPost:
			if target := args.Get("to"); target != "" {
				err = s.Blobs.SharedRename(ctx, actor, id, name, target, false)
			} else {
				err = s.Blobs.SharedMkdir(ctx, actor, id, name, 0755, false)
			}
		case http.MethodDelete:
			err = s.Blobs.SharedRemove(ctx, actor, id, name, args.Get("recursive") == "1")
		}
		if errors.Is(err, blob.ErrVersionConflict) {
			apperror.WriteHTTP(w, http.StatusPreconditionFailed, "file_conflict", "The file has changed. Reload it before saving")
			return
		}
		if err != nil {
			s.LibraryError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}).ServeHTTP(c.Response(), c.Request())
	return nil
}
