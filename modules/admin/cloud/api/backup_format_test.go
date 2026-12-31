package adminapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBackupUploadFinalBoundary(t *testing.T) {
	const part = "--backup\r\nContent-Disposition: form-data; name=\"file\"\r\n\r\n{}\r\n--backup"
	read := func(suffix string) (BackupUpload, error) {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(part+suffix))
		request.Header.Set("Content-Type", "multipart/form-data; boundary=backup")
		return ReadBackupUpload(httptest.NewRecorder(), request, 1024)
	}
	if upload, err := read("--"); err != nil || string(upload.data) != "{}" {
		t.Fatalf("final boundary without trailing newline: %q, %v", upload.data, err)
	}
	if _, err := read(""); !errors.Is(err, ErrBackupFile) {
		t.Fatalf("truncated boundary: %v", err)
	}
}
