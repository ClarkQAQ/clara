package deviceagent

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"clara/pkg/appwire"
	"clara/pkg/tool/fs/host"
	"clara/pkg/util/errs"
)

func TestDesktopBurstIsFramedWithoutLosingBytes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	root := t.TempDir()
	files, err := host.New(root)
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.Repeat([]byte("中文"), 200000)
	if err := os.WriteFile(filepath.Join(root, "data"), body, 0600); err != nil {
		t.Fatal(err)
	}
	var got []byte
	request := appwire.DesktopRequest{ID: 4, Method: "exec", Command: "cat data", Path: ".", MaxOutput: 1024, OutputChunks: true}
	result, err := execute(t.Context(), files, request, func(frame appwire.DesktopResponse) error {
		if !frame.More || frame.ID != request.ID || len(frame.Data) > appwire.DesktopChunkSize || frame.Offset != int64(len(got)) {
			t.Fatalf("invalid chunk at %d", frame.Offset)
		}
		got = append(got, frame.Data...)
		return nil
	})
	if err != nil || result.ExitCode != 0 || result.More || result.Offset != int64(len(body)) || !bytes.Equal(got, body) {
		t.Fatalf("got %d of %d, status %d: %v", len(got), len(body), result.ExitCode, err)
	}
	request.OutputChunks = false
	request.Command = "echo ran > executed"
	if _, err := execute(t.Context(), files, request, nil); !errs.IsCode(err, errs.CodeUnsupported) || !strings.Contains(err.Error(), "Clara Cloud") {
		t.Errorf("incompatible command: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "executed")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("command ran before checking output support: %v", err)
	}
}
