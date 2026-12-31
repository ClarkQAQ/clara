package storageapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"path"
	"strings"
	"unicode/utf8"

	"clara/internal/selected/cloud/cloud/endpoint"
	blob "clara/internal/selected/storage/cloud"
)

const (
	PreviewUnknown = "application/octet-stream"
	PreviewDOCX    = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	PreviewXLSX    = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	PreviewPPTX    = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
)

func (s StorageAPI) detectPreviewType(ctx context.Context, content blob.DownloadContent) (string, error) {
	prefix, err := s.contentPrefix(ctx, content)
	if err != nil {
		return "", err
	}
	if http.DetectContentType(prefix) == "application/zip" {
		var source io.ReaderAt = bytes.NewReader(prefix)
		if content.Size > int64(len(prefix)) {
			source = previewArchive{ctx, s.Blobs, content}
		}
		switch blob.OfficeFormat(source, content.Size) {
		case "docx":
			return PreviewDOCX, nil
		case "xlsx":
			return PreviewXLSX, nil
		case "pptx":
			return PreviewPPTX, nil
		default:
			return PreviewUnknown, ctx.Err()
		}
	}
	return PreviewFileType(content.Path, prefix, int64(len(prefix)) == content.Size), nil
}

type previewArchive struct {
	ctx     context.Context
	store   *blob.Store
	content blob.DownloadContent
}

func (a previewArchive) ReadAt(p []byte, offset int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	length := min(int64(len(p)), a.content.Size-offset)
	if length <= 0 {
		return 0, io.EOF
	}
	reader, err := a.store.OpenDownloadRange(a.ctx, a.content, offset, length)
	if err != nil {
		return 0, err
	}
	n, err := io.ReadFull(reader, p[:length])
	err = errors.Join(err, reader.Close())
	if err == nil && n < len(p) {
		err = io.EOF
	}
	return n, err
}

func (s StorageAPI) contentPrefix(ctx context.Context, content blob.DownloadContent) ([]byte, error) {
	size := min(content.Size, 512)
	if size <= 0 {
		return nil, nil
	}
	reader, err := s.Blobs.OpenDownloadRange(ctx, content, 0, size)
	if err != nil {
		return nil, err
	}
	prefix := make([]byte, size)
	_, err = io.ReadFull(reader, prefix)
	return prefix, errors.Join(err, reader.Close())
}

func PreviewFileType(name string, prefix []byte, complete bool) string {
	extension := strings.ToLower(path.Ext(name))
	if len(prefix) >= 16 && string(prefix[4:8]) == "ftyp" {
		switch string(prefix[8:12]) {
		case "avif", "avis":
			return "image/avif"
		case "heic", "heix":
			return "image/heic"
		case "mif1", "msf1":
			return "image/heif"
		case "M4A ", "M4B ":
			return "audio/mp4"
		case "qt  ":
			return "video/quicktime"
		case "isom", "iso2", "iso4", "iso5", "iso6", "mp41", "mp42", "avc1", "dash", "M4V ":
			return mp4PreviewType(extension)
		}
	}
	if bytes.HasPrefix(prefix, []byte("fLaC")) {
		return "audio/flac"
	}
	if bytes.HasPrefix(prefix, []byte{0xff, 0xfe}) {
		return PreviewUnknown
	}
	if len(prefix) >= 4 && prefix[0] == 0xff && prefix[1]&0xe0 == 0xe0 {
		switch {
		case prefix[1]&0xf6 == 0xf0 && len(prefix) >= 7:
			return "audio/aac"
		case prefix[1]&0x18 != 0x08 && prefix[1]&0x06 != 0 && prefix[2]&0xf0 != 0 && prefix[2]&0xf0 != 0xf0 && prefix[2]&0x0c != 0x0c:
			return "audio/mpeg"
		}
	}
	typeFromBytes := http.DetectContentType(prefix)
	switch typeFromBytes {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp", "image/x-icon", "audio/mpeg", "application/pdf":
		return typeFromBytes
	case "audio/wave":
		return "audio/wav"
	case "application/ogg", "audio/ogg":
		if extension == ".ogv" || bytes.Contains(prefix, []byte("theora")) {
			return "video/ogg"
		}
		return "audio/ogg"
	case "video/mp4":
		return mp4PreviewType(extension)
	case "video/webm":
		if extension == ".weba" {
			return "audio/webm"
		}
		return typeFromBytes
	case "application/zip":
		switch extension {
		case ".docx":
			return PreviewDOCX
		case ".xlsx":
			return PreviewXLSX
		case ".pptx":
			return PreviewPPTX
		}
	}
	if previewText(prefix, complete) {
		switch extension {
		case ".md", ".markdown":
			return "text/markdown"
		case ".csv":
			return "text/csv"
		case ".tsv":
			return "text/tab-separated-values"
		case ".txt", ".json":
			return "text/plain"
		default:
			if len(prefix) > 0 {
				return "text/plain"
			}
			mediaType, _, _ := mime.ParseMediaType(mime.TypeByExtension(extension))
			if strings.HasPrefix(mediaType, "text/") {
				return "text/plain"
			}
		}
	}
	return PreviewUnknown
}

func mp4PreviewType(extension string) string {
	if extension == ".m4a" || extension == ".m4b" {
		return "audio/mp4"
	}
	return "video/mp4"
}

func previewText(prefix []byte, complete bool) bool {
	for len(prefix) > 0 {
		value, size := utf8.DecodeRune(prefix)
		if value == utf8.RuneError && size == 1 {
			return !complete && !utf8.FullRune(prefix)
		}
		if value < ' ' && value != '\t' && value != '\n' && value != '\r' && value != '\f' {
			return false
		}
		prefix = prefix[size:]
	}
	return true
}

func (s StorageAPI) servePreviewContent(w http.ResponseWriter, r *http.Request, content blob.DownloadContent, contentType string) {
	var disposition string
	if strings.HasPrefix(contentType, "text/") {
		contentType += "; charset=utf-8"
	} else if !strings.HasPrefix(contentType, "image/") && !strings.HasPrefix(contentType, "audio/") && !strings.HasPrefix(contentType, "video/") {
		disposition = attachmentDisposition("", path.Base(content.Path))
	}
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	rangeValue := r.Header.Get("Range")
	if r.Method != http.MethodGet || rangeValue == "" || strings.Contains(rangeValue, ",") {
		s.ServeTransferContent(w, r, content, contentType, disposition)
		return
	}

	// Let ServeContent resolve conditional requests and normalize a single range before opening storage.
	head := r.WithContext(r.Context())
	head.Method = http.MethodHead
	probe := previewResponseHead{header: w.Header().Clone()}
	probe.header.Set("ETag", `"`+content.Revision+`"`)
	serveTransferReader(&probe, head, path.Base(content.Path), content.Modified, &downloadStream{size: content.Size}, contentType, disposition)
	switch probe.status {
	case http.StatusOK:
		full := r.Clone(r.Context())
		full.Header.Del("Range")
		s.ServeTransferContent(w, full, content, contentType, disposition)
	case http.StatusPartialContent:
		s.servePreviewRange(w, r, content, probe.header)
	default:
		maps.Copy(w.Header(), probe.header)
		w.WriteHeader(probe.status)
	}
}

func (s StorageAPI) servePreviewRange(w http.ResponseWriter, r *http.Request, content blob.DownloadContent, headers http.Header) {
	var from, to, size int64
	if _, err := fmt.Sscanf(headers.Get("Content-Range"), "bytes %d-%d/%d", &from, &to, &size); err != nil || size != content.Size {
		s.LibraryError(w, r, errors.New("invalid generated preview range"))
		return
	}
	length := to - from + 1
	reader, err := s.Blobs.OpenDownloadRange(r.Context(), content, from, length)
	if err != nil {
		s.LibraryError(w, r, err)
		return
	}
	defer reader.Close()
	maps.Copy(w.Header(), headers)
	w.WriteHeader(http.StatusPartialContent)
	if _, err := io.CopyN(s.TransferWriter(w, r), reader, length); err != nil && r.Context().Err() == nil && s.Log != nil {
		s.Log.ErrorContext(r.Context(), "preview range failed", "error_type", endpoint.ErrorType(err))
	}
}

type previewResponseHead struct {
	header http.Header
	status int
}

func (p *previewResponseHead) Header() http.Header         { return p.header }
func (p *previewResponseHead) WriteHeader(status int)      { p.status = status }
func (p *previewResponseHead) Write(b []byte) (int, error) { return len(b), nil }
