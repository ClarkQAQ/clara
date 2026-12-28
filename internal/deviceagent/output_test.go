package deviceagent

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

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

func TestDesktopExecClosesInputAndReturnsBackgroundStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	t.Setenv("SHELL", "/bin/sh")
	files, err := host.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		command string
		timeout bool
	}{
		{"cat; printf ready; exit 5", false},
		{"printf ready; sleep 12 & exit 5", true},
	} {
		var got strings.Builder
		request := appwire.DesktopRequest{ID: 1, Method: "exec", Path: ".", Command: tc.command, OutputChunks: true, Timeout: time.Second}
		result, err := execute(t.Context(), files, request, func(frame appwire.DesktopResponse) error { got.Write(frame.Data); return nil })
		if err != nil || got.String() != "ready" || result.ExitCode != 5 || result.TimedOut != tc.timeout || (result.ShellExitAfter > 0) != tc.timeout {
			t.Errorf("%s: %+v, output=%q, err=%v", tc.command, result, got.String(), err)
		}
	}
}

func TestDesktopExecStreamsBeforeExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	root := t.TempDir()
	files, err := host.New(root)
	if err != nil {
		t.Fatal(err)
	}
	request := appwire.DesktopRequest{ID: 2, Method: "exec", Command: "echo first; while [ ! -e ready ]; do sleep .05; done; printf last", Path: ".", Timeout: 5 * time.Second, OutputChunks: true}
	var output bytes.Buffer
	result, err := execute(t.Context(), files, request, func(frame appwire.DesktopResponse) error {
		if frame.Offset != int64(output.Len()) {
			t.Errorf("offset %d after %d bytes", frame.Offset, output.Len())
		}
		output.Write(frame.Data)
		if output.String() == "first\n" {
			return os.WriteFile(filepath.Join(root, "ready"), nil, 0600)
		}
		return nil
	})
	if err != nil || result.TimedOut || result.ExitCode != 0 || output.String() != "first\nlast" {
		t.Fatalf("desktop command: %+v %q %v", result, output.String(), err)
	}
}
