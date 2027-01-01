package storageapi

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strconv"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/selected/cloud/cloud/endpoint"
	blob "clara/internal/selected/storage/cloud"
)

func (s StorageAPI) libraryArchives(w http.ResponseWriter, r *http.Request, actor string) {
	q := r.URL.Query()
	id, action, cursor := q.Get("id"), q.Get("action"), q.Get("cursor")
	ctx := r.Context()
	var result any
	var err error
	switch r.Method {
	case "GET":
		switch {
		case id == "":
			result, err = s.Blobs.Archives(ctx, actor, cursor)
		case action == "conflicts":
			result, err = s.Blobs.ArchiveConflicts(ctx, actor, id, cursor)
		default:
			result, err = s.Blobs.Archive(ctx, actor, id)
		}
	case "PUT":
		offset, e := strconv.ParseInt(q.Get("offset"), 10, 64)
		if e != nil {
			err = fs.ErrInvalid
			break
		}
		if action == "confirm" {
			result, err = s.Blobs.ConfirmArchivePart(ctx, actor, id, offset, q.Get("etag"))
		} else {
			r = s.UploadRequest(w, r)
			result, err = s.Blobs.AppendArchive(r.Context(), actor, id, offset, r.ContentLength, r.Body)
		}
	case "POST":
		switch action {
		case "":
			var request blob.ArchiveRequest
			if json.NewDecoder(r.Body).Decode(&request) != nil {
				err = fs.ErrInvalid
				break
			}
			result, err = s.Blobs.CreateArchive(ctx, actor, request)
		case "clear":
			result, err = s.Blobs.ClearArchiveHistory(ctx, actor)
		case "progress":
			var progress struct {
				Offset *int64 `json:"offset"`
				Bytes  int64  `json:"bytes"`
			}
			if legacyHeartbeat.accepts(r) {
				err = s.Blobs.RenewArchiveUpload(ctx, actor, id)
			} else if decodeTransferJSON(r, &progress, false) != nil || progress.Offset == nil {
				err = fs.ErrInvalid
			} else {
				err = s.Blobs.ReportArchiveProgress(ctx, actor, id, *progress.Offset, progress.Bytes)
			}
			if err == nil {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		case "part":
			result, err = s.Blobs.ArchivePart(ctx, actor, id)
		case "download":
			result, err = s.archiveTicket(ctx, actor, id)
		default:
			result, err = s.Blobs.ChangeArchive(ctx, actor, id, action)
		}
	}
	if err != nil {
		s.LibraryError(w, r, err)
		return
	}
	endpoint.WriteJSON(w, http.StatusOK, result)
}
func (s StorageAPI) archiveTicket(ctx context.Context, actor, id string) (map[string]string, error) {
	job, err := s.Blobs.Archive(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if job.State != "done" || job.Operation != "export" || job.ExpiresAt <= time.Now().UnixMilli() {
		return nil, fs.ErrNotExist
	}
	address, err := s.SignDownloadTicket(DownloadTicket{Account: actor, Target: TransferTarget{Kind: "archive", EntryID: id, Name: attachmentName(job.Name, "files.zip")}, Purpose: "download", Expiry: time.Now().Add(downloadLifetime).Unix()})
	return map[string]string{"url": address}, err
}
func (s StorageAPI) serveArchive(w http.ResponseWriter, r *http.Request, ticket DownloadTicket) {
	disposition := attachmentDisposition(ticket.Target.Name, "files.zip")
	started := false
	err := s.Blobs.ArchiveDownload(r.Context(), ticket.Account, ticket.Target.EntryID, disposition, time.Unix(ticket.Expiry, 0), func(address string, local *os.File, remote io.ReadCloser, job *ent.ArchiveJob) error {
		started = true
		if address != "" {
			http.Redirect(w, r, address, http.StatusTemporaryRedirect)
			return nil
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", disposition)
		if local != nil {
			http.ServeContent(s.TransferWriter(w, r), r, job.Name, time.UnixMilli(job.UpdatedAt), local)
			return nil
		}
		w.Header().Set("Content-Length", strconv.FormatInt(job.Bytes, 10))
		if r.Method == "HEAD" {
			return nil
		}
		_, err := io.Copy(s.TransferWriter(w, r), remote)
		return err
	})
	if err != nil && !started {
		s.LibraryError(w, r, err)
	}
}
