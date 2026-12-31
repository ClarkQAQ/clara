package blob

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strings"

	"clara/pkg/util/zipstream"
)

// Determine size policy from the content so renaming an object cannot
// change the limit. A generic ZIP is not necessarily an Office document.
func FileKind(body []byte) string {
	kind := prefixKind(body)
	if kind == "zip" {
		return officeKind(bytes.NewReader(body), int64(len(body)))
	}
	return kind
}

func prefixKind(data []byte) string {
	if len(data) >= 12 && string(data[4:8]) == "ftyp" {
		switch string(data[8:12]) {
		case "avif", "avis", "heic", "heix", "mif1", "msf1":
			return "image"
		case "M4A ", "M4B ":
			return "audio"
		case "qt  ", "isom", "iso2", "iso4", "iso5", "iso6", "mp41", "mp42", "avc1", "dash", "M4V ":
			return "video"
		}
	}
	if bytes.HasPrefix(data, []byte("fLaC")) {
		return "audio"
	}
	if bytes.HasPrefix(data, []byte("II*\x00")) || bytes.HasPrefix(data, []byte("MM\x00*")) {
		return "image"
	}
	mime := http.DetectContentType(data)
	switch mime {
	case "application/ogg":
		return "audio"
	case "application/pdf":
		return "pdf"
	case "application/zip":
		return "zip"
	}
	group, _, _ := strings.Cut(mime, "/")
	switch group {
	case "image", "audio", "video", "text":
		return group
	}
	// Sniff BOMs first. A UTF-16LE prefix can resemble an MPEG frame header.
	if len(data) >= 4 && data[0] == 0xff && data[1]&0xe0 == 0xe0 {
		return "audio"
	}
	return ""
}

func officeKind(reader io.ReaderAt, size int64) string {
	if OfficeFormat(reader, size) != "" {
		return "office"
	}
	return ""
}

// OfficeFormat identifies OOXML packages from the ZIP directory without
// decompressing the document or relying on the current filename.
func OfficeFormat(reader io.ReaderAt, size int64) string {
	var types bool
	var format string
	err := zipstream.Walk(context.Background(), reader, size, func(f *zip.File) error {
		switch f.Name {
		case "[Content_Types].xml":
			types = true
		case "word/document.xml":
			format = "docx"
		case "ppt/presentation.xml":
			format = "pptx"
		case "xl/workbook.xml":
			format = "xlsx"
		}
		if types && format != "" {
			return io.EOF
		}
		return nil
	})
	//nolint:errorlint // Only the visitor's exact stop signal confirms the format.
	if err == io.EOF {
		return format
	}
	return ""
}

type FileSizeError struct {
	Kind  string
	Limit int64
}

func (e *FileSizeError) Error() string {
	return fmt.Sprintf("File exceeds the %s size limit (%d bytes)", e.Kind, e.Limit)
}

func (e *FileSizeError) Is(target error) bool {
	return target == ErrTreeLimit || target == fs.ErrInvalid
}

func (s *storage) checkSize(kind string, size int64) error {
	if limit := s.fileLimit(kind); size > limit {
		if kind == "" || kind == "zip" {
			kind = "file"
		}
		return &FileSizeError{Kind: kind, Limit: limit}
	}
	return nil
}

func (s *Store) CheckFile(data []byte) error {
	return s.checkSize(FileKind(data), int64(len(data)))
}
