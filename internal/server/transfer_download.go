package server

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode"

	"clara/internal/apipath"
	"clara/internal/apperror"
	"clara/internal/blob"
)

type transferDownloadResponse struct {
	URL             string `json:"url"`
	ExpiresAt       int64  `json:"expiresAt"`
	Revision        string `json:"revision"`
	ContentType     string `json:"contentType"`
	Size            int64  `json:"size"`
	BackupAvailable bool   `json:"backupAvailable,omitempty"`
}

func (s *Server) prepareTransferDownload(w http.ResponseWriter, r *http.Request, account string) {
	var request struct {
		Target  transferTarget `json:"target"`
		Purpose string         `json:"purpose"`
	}
	if err := decodeTransferJSON(r, &request, false); err != nil {
		s.libraryError(w, r, err)
		return
	}
	result, err := s.issueTransferDownload(r.Context(), account, request.Target, request.Purpose)
	if errors.Is(err, errDownloadKey) {
		apperror.WriteHTTP(w, http.StatusServiceUnavailable, "download_signing_unavailable", "The file download signing key is not configured")
		return
	}
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	libraryJSON(w, http.StatusOK, result)
}

func (s *Server) issueTransferDownload(ctx context.Context, account string, target transferTarget, purpose string) (transferDownloadResponse, error) {
	if purpose != "download" && purpose != "read" && purpose != "preview" {
		return transferDownloadResponse{}, fs.ErrInvalid
	}
	if purpose == "preview" && target.Kind != "file" && target.Kind != "conversation_file" && target.Kind != "shared" && target.Kind != "pack_sticker" && target.Kind != "library" {
		return transferDownloadResponse{}, fs.ErrInvalid
	}
	result := transferDownloadResponse{ContentType: transferContentType(target)}
	if target.Kind == "pack_zip" {
		if purpose != "download" {
			return transferDownloadResponse{}, fs.ErrInvalid
		}
		revision, err := s.packZipRevision(ctx, account, target)
		if err != nil {
			return transferDownloadResponse{}, err
		}
		result.Revision = revision
	} else {
		content, err := s.resolveDownloadContent(ctx, account, target)
		if err != nil {
			return transferDownloadResponse{}, err
		}
		result.Revision, result.Size = content.Revision, content.Size
		if purpose == "preview" {
			result.ContentType, err = s.detectPreviewType(ctx, content)
			if err != nil {
				return transferDownloadResponse{}, err
			}
		}
	}
	if target.Kind == "instructions" && purpose == "read" {
		_, err := s.resolveDownloadContent(ctx, account, transferTarget{Kind: "instructions_backup"})
		result.BackupAvailable = err == nil
		if err != nil && !errors.Is(err, fs.ErrNotExist) && s.Log != nil {
			s.Log.WarnContext(ctx, "legacy instructions metadata lookup failed", "error_type", errorType(err))
		}
	}
	target.Name = attachmentName(target.Name, "")
	expiresAt := time.Now().Add(downloadLifetime).Unix()
	result.ExpiresAt = expiresAt * 1000
	ticket := downloadTicket{
		Account: account, Target: target, Purpose: purpose, Hash: result.Revision, Expiry: expiresAt,
	}
	if purpose == "preview" {
		ticket.ContentType = result.ContentType
	}
	url, err := s.signDownloadTicket(ticket)
	// Keep the signed URL short even if the selected skill names span many pages.
	if errors.Is(err, fs.ErrInvalid) && target.Kind == "pack_zip" && len(target.IDs) > 0 {
		ticket.Selection, err = s.Blobs.SavePackSelection(ctx, account, target.EntryID, ticket.Hash, target.IDs, time.Unix(expiresAt, 0))
		if err != nil {
			return transferDownloadResponse{}, err
		}
		ticket.Target.IDs = nil
		url, err = s.signDownloadTicket(ticket)
	}
	result.URL = url
	return result, err
}

func (s *Server) resolveDownloadContent(ctx context.Context, account string, target transferTarget) (blob.DownloadContent, error) {
	if target.Kind == "library" {
		return s.Blobs.LibraryContent(ctx, account, target.EntryID)
	}
	if target.Kind == "conversation_file" && blob.ChatFileID(target.Path) != "" {
		return s.Blobs.ChatFileContent(ctx, account, target.Path)
	}
	if target.Kind == "conversation_upload" {
		return blob.DownloadContent{}, fs.ErrInvalid
	}
	if target.Kind == "shared" {
		return s.Blobs.SharedDownloadMetadata(ctx, account, target.EntryID, target.Path)
	}
	if target.Kind == "pack_sticker" {
		pack, err := s.Blobs.GetPack(ctx, account, target.EntryID)
		if err != nil {
			return blob.DownloadContent{}, err
		}
		if pack.Kind != blob.StickerPacks {
			return blob.DownloadContent{}, fs.ErrInvalid
		}
		return s.Blobs.PackDownloadMetadata(ctx, account, target.EntryID, target.Path)
	}
	resolved, err := s.resolveTransferTarget(ctx, account, target)
	if err != nil {
		return blob.DownloadContent{}, err
	}
	return resolved.store.DownloadMetadata(ctx, account, resolved.name)
}

func (s *Server) serveDownloadTicket(w http.ResponseWriter, r *http.Request, ticket downloadTicket) {
	expiresAt := time.Unix(ticket.Expiry, 0)
	if ticket.Target.Kind == "pack_zip" {
		if ticket.Selection != "" {
			ids, err := s.Blobs.PackSelection(r.Context(), ticket.Account, ticket.Target.EntryID, ticket.Hash, ticket.Selection)
			if err != nil {
				s.libraryError(w, r, err)
				return
			}
			ticket.Target.IDs = ids
		}
		s.servePackZip(w, r, ticket.Account, ticket.Target, ticket.Hash)
		return
	}
	// Only the administrator RPC issues digest-based tickets. The ordinary
	// transfer target resolver continues to require account file references.
	var content blob.DownloadContent
	var err error
	if ticket.Target.Kind == "admin_blob" {
		content, err = s.Blobs.AdminContent(r.Context(), ticket.Hash, ticket.Target.Name)
	} else {
		content, err = s.resolveDownloadContent(r.Context(), ticket.Account, ticket.Target)
	}
	if err != nil || content.Revision != ticket.Hash {
		http.NotFound(w, r)
		return
	}
	if ticket.Purpose == "preview" {
		s.servePreviewContent(w, r, content, ticket.ContentType)
		return
	}
	contentType := transferContentType(ticket.Target)
	var disposition string
	if ticket.Purpose == "download" {
		name := path.Base(content.Path)
		if ticket.Target.Kind == "instructions_backup" {
			name = "AGENTS.legacy.md"
		}
		disposition = attachmentDisposition(ticket.Target.Name, name)
	}
	if ticket.Target.Kind != "admin_blob" && ticket.Target.Kind != "shared" && ticket.Target.Kind != "library" && ticket.Target.Kind != "pack_sticker" && canRedirectDownload(r) {
		public := ticket.Purpose == "download" && ticket.Target.Kind == "file"
		location, err := s.Blobs.DownloadRedirect(r.Context(), content, contentType, disposition, expiresAt, public)
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		if location != "" {
			http.Redirect(w, r, location, http.StatusFound)
			return
		}
	}
	s.serveTransferContent(w, r, content, contentType, disposition)
}

func canRedirectDownload(r *http.Request) bool {
	if r.Method != http.MethodGet || r.Header.Get(apipath.TransferModeHeader) == "relay" {
		return false
	}
	for _, header := range []string{"Range", "If-Range", "If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since"} {
		if r.Header.Get(header) != "" {
			return false
		}
	}
	return true
}

func transferContentType(target transferTarget) string {
	switch target.Kind {
	case "instructions", "resident_instructions", "instructions_backup", "project_instructions", "memory", "index":
		return "text/plain; charset=utf-8"
	case "pack_zip":
		return "application/zip"
	default:
		return "application/octet-stream"
	}
}

func attachmentName(name, fallback string) string {
	if name == "" {
		name = fallback
	}
	if len(name) > 255 {
		name = strings.ToValidUTF8(name[:255], "")
	}
	name = strings.Map(func(char rune) rune {
		if unicode.IsControl(char) || char == '/' || char == '\\' {
			return '_'
		}
		return char
	}, strings.ToValidUTF8(name, "_"))
	if name == "." || name == ".." {
		return "download"
	}
	return name
}

func attachmentDisposition(name, fallback string) string {
	return mime.FormatMediaType("attachment", map[string]string{"filename": attachmentName(name, fallback)})
}

func (s *Server) serveTransferContent(w http.ResponseWriter, r *http.Request, content blob.DownloadContent, contentType, disposition string) {
	ctx := r.Context()
	name := path.Base(content.Path)
	serve := func(reader io.ReadSeeker) {
		w.Header().Set("ETag", `"`+content.Revision+`"`)
		serveTransferReader(w, r, name, content.Modified, reader, contentType, disposition)
	}
	if r.Method == http.MethodHead {
		serve(&downloadStream{size: content.Size})
		return
	}
	reader, err := s.Blobs.OpenDownload(ctx, content)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	defer reader.Close()
	if r.Header.Get("Range") != "" {
		staged, err := blob.StageContent(ctx, reader, content.Size)
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		defer staged.Close()
		file, err := staged.Open()
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		defer file.Close()
		serve(file)
		return
	}
	if content.Size == 0 {
		if _, err := io.Copy(io.Discard, reader); err != nil {
			s.libraryError(w, r, err)
			return
		}
	}
	stream := downloadStream{source: reader, size: content.Size}
	serve(&stream)
	if stream.readError != nil && !errors.Is(stream.readError, context.Canceled) && s.Log != nil {
		s.Log.ErrorContext(ctx, "download stream failed", "error_type", errorType(stream.readError))
	}
}

func serveTransferReader(w http.ResponseWriter, r *http.Request, name string, modified time.Time, reader io.ReadSeeker, contentType, disposition string) {
	w.Header().Set("Content-Type", contentType)
	if disposition != "" {
		w.Header().Set("Content-Disposition", disposition)
	}
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, name, modified, reader)
}

// For full responses, ServeContent only seeks to measure the length. The
// underlying reader stays forward-only so it can verify the stream once.
type downloadStream struct {
	source       io.Reader
	size         int64
	offset       int64
	sourceOffset int64
	readError    error
}

func (r *downloadStream) Read(buf []byte) (int, error) {
	if r.source == nil {
		return 0, io.EOF
	}
	if r.offset != r.sourceOffset {
		return 0, fs.ErrInvalid
	}
	n, err := r.source.Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
		r.readError = err
	}
	r.sourceOffset += int64(n)
	r.offset += int64(n)
	return n, err
}

func (r *downloadStream) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += r.offset
	case io.SeekEnd:
		offset += r.size
	case io.SeekStart:
	default:
		return 0, fs.ErrInvalid
	}
	if offset < 0 {
		return 0, fs.ErrInvalid
	}
	r.offset = offset
	return offset, nil
}
