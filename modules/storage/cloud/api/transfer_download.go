package storageapi

import (
	"cmp"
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
	"clara/internal/selected/cloud/cloud/endpoint"
	blob "clara/internal/selected/storage/cloud"
	"clara/pkg/util/transferidle"
)

type TransferDownloadResponse struct {
	blob.ImagePreview
	URL         string `json:"url"`
	ExpiresAt   int64  `json:"expiresAt"`
	Revision    string `json:"revision"`
	ContentType string `json:"contentType"`
	Size        int64  `json:"size"`
	DefaultText string `json:"defaultText,omitempty"`
}

func (s StorageAPI) PrepareTransferDownload(w http.ResponseWriter, r *http.Request, account string) {
	var request struct {
		Target  TransferTarget `json:"target"`
		Purpose string         `json:"purpose"`
	}
	if err := decodeTransferJSON(r, &request, false); err != nil {
		s.LibraryError(w, r, err)
		return
	}
	result, err := s.issueTransferDownload(r.Context(), account, request.Target, request.Purpose)
	if errors.Is(err, errDownloadKey) {
		apperror.WriteHTTP(w, http.StatusServiceUnavailable, "download_signing_unavailable", "The file download signing key is not configured")
		return
	}
	if err != nil {
		s.LibraryError(w, r, err)
		return
	}
	endpoint.WriteJSON(w, http.StatusOK, result)
}

func (s StorageAPI) issueTransferDownload(ctx context.Context, account string, target TransferTarget, purpose string) (TransferDownloadResponse, error) {
	if purpose != "download" && purpose != "read" && purpose != "preview" {
		return TransferDownloadResponse{}, fs.ErrInvalid
	}
	if purpose == "preview" && target.Kind != "file" && target.Kind != "conversation_file" && target.Kind != "shared" && target.Kind != "library" {
		return TransferDownloadResponse{}, fs.ErrInvalid
	}
	result := TransferDownloadResponse{ContentType: transferContentType(target)}
	{
		content, err := s.resolveDownloadContent(ctx, account, target)
		if err != nil {
			return TransferDownloadResponse{}, err
		}
		result.Revision, result.Size = content.Revision, content.Size
		if purpose == "read" {
			result.DefaultText = blob.DefaultInstructions(blob.Scope(target.Kind))
		}
		if purpose == "preview" {
			result.ImagePreview = content.ImagePreview
			result.ContentType, err = s.detectPreviewType(ctx, content)
			if err != nil {
				return TransferDownloadResponse{}, err
			}
		}
	}
	target.Name = attachmentName(target.Name, "")
	expiresAt := time.Now().Add(downloadLifetime).Unix()
	result.ExpiresAt = expiresAt * 1000
	ticket := DownloadTicket{
		Account: account, Target: target, Purpose: purpose, Hash: result.Revision, Expiry: expiresAt,
	}
	if purpose == "preview" {
		ticket.ContentType = result.ContentType
	}
	url, err := s.SignDownloadTicket(ticket)
	result.URL = url
	return result, err
}

func (s StorageAPI) resolveDownloadContent(ctx context.Context, account string, target TransferTarget) (blob.DownloadContent, error) {
	if target.Kind == "library" {
		return s.Blobs.LibraryContent(ctx, account, target.EntryID)
	}
	if target.Kind == "conversation_file" {
		if !blob.IsConversationFilePath(target.Path) {
			return blob.DownloadContent{}, fs.ErrInvalid
		}
		return s.Blobs.ChatFileContent(ctx, account, target.Path)
	}
	if target.Kind == "conversation_upload" {
		return blob.DownloadContent{}, fs.ErrInvalid
	}
	if target.Kind == "shared" {
		return s.Blobs.SharedDownloadMetadata(ctx, account, target.EntryID, target.Path)
	}
	resolved, err := s.resolveTransferTarget(ctx, account, target)
	if err != nil {
		return blob.DownloadContent{}, err
	}
	content, err := resolved.store.DownloadMetadata(ctx, account, resolved.name)
	if target.Kind == "project_instructions" && errors.Is(err, fs.ErrNotExist) {
		return blob.EmptyDocument(resolved.name), nil
	}
	return content, err
}

func (s StorageAPI) serveDownloadTicket(w http.ResponseWriter, r *http.Request, ticket DownloadTicket) {
	if ticket.Target.Kind == "archive" {
		s.serveArchive(w, r, ticket)
		return
	}
	expiresAt := time.Unix(ticket.Expiry, 0)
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
		disposition = attachmentDisposition(ticket.Target.Name, name)
	}
	if ticket.Target.Kind != "admin_blob" && ticket.Target.Kind != "shared" && ticket.Target.Kind != "library" && canRedirectDownload(r) {
		public := ticket.Purpose == "download" && ticket.Target.Kind == "file"
		location, err := s.Blobs.DownloadRedirect(r.Context(), content, contentType, disposition, expiresAt, public)
		if err != nil {
			s.LibraryError(w, r, err)
			return
		}
		if location != "" {
			http.Redirect(w, r, location, http.StatusFound)
			return
		}
	}
	s.ServeTransferContent(w, r, content, contentType, disposition)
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

func transferContentType(target TransferTarget) string {
	switch target.Kind {
	case "instructions", "resident_instructions", "project_instructions", "memory":
		return "text/plain; charset=utf-8"

	default:
		return "application/octet-stream"
	}
}

func attachmentName(name, fallback string) string {
	name = cmp.Or(name, fallback)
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

// A slow source must not consume the destination's write budget. Set a
// fresh deadline only while a potentially blocking write is in progress.
type TransferWriter struct {
	http.ResponseWriter
	control *http.ResponseController
	timeout time.Duration
}

func (w TransferWriter) Write(data []byte) (int, error) {
	// Some in-memory downloads arrive in one Write. Slice them into the
	// same size chunks used by io.Copy so every write gets an idle budget.
	const chunk = 32 << 10
	written := 0
	defer w.control.SetWriteDeadline(time.Time{})
	for len(data) > 0 {
		_ = w.control.SetWriteDeadline(time.Now().Add(w.timeout))
		n, err := w.ResponseWriter.Write(data[:min(len(data), chunk)])
		written += n
		if err != nil {
			return written, err
		}
		if n == 0 {
			return written, io.ErrShortWrite
		}
		data = data[n:]
	}
	return written, nil
}

func (s StorageAPI) TransferWriter(w http.ResponseWriter, r *http.Request) http.ResponseWriter {
	if transferidle.Owned(r.Context()) || r.Method == http.MethodHead {
		return w
	}
	return TransferWriter{w, http.NewResponseController(w), transferidle.Timeout(r.Context(), s.Blobs.Limits().HTTPTimeout)}
}

// ServeAttachment streams an authorized revision under a sanitized display
// name. An empty name uses the basename of the stored path.
func (s StorageAPI) ServeAttachment(w http.ResponseWriter, r *http.Request, content blob.DownloadContent, name string) {
	s.ServeTransferContent(w, r, content, "application/octet-stream", attachmentDisposition(name, path.Base(content.Path)))
}

func (s StorageAPI) ServeTransferContent(w http.ResponseWriter, r *http.Request, content blob.DownloadContent, contentType, disposition string) {
	ctx := r.Context()
	name := path.Base(content.Path)
	serve := func(reader io.ReadSeeker) {
		w.Header().Set("ETag", `"`+content.Revision+`"`)
		serveTransferReader(s.TransferWriter(w, r), r, name, content.Modified, reader, contentType, disposition)
	}
	if r.Method == http.MethodHead {
		serve(&downloadStream{size: content.Size})
		return
	}
	reader, err := s.Blobs.OpenDownload(ctx, content)
	if err != nil {
		s.LibraryError(w, r, err)
		return
	}
	defer reader.Close()
	if r.Header.Get("Range") != "" {
		staged, err := blob.StageContent(ctx, reader, content.Size)
		if err != nil {
			s.LibraryError(w, r, err)
			return
		}
		defer staged.Close()
		file, err := staged.Open()
		if err != nil {
			s.LibraryError(w, r, err)
			return
		}
		defer file.Close()
		serve(file)
		return
	}
	if content.Size == 0 {
		if _, err := io.Copy(io.Discard, reader); err != nil {
			s.LibraryError(w, r, err)
			return
		}
	}
	stream := downloadStream{source: reader, size: content.Size}
	serve(&stream)
	if stream.readError != nil && !errors.Is(stream.readError, context.Canceled) && s.Log != nil {
		s.Log.ErrorContext(ctx, "download stream failed", "error_type", endpoint.ErrorType(stream.readError))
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
