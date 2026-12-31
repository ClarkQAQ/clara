package deviceagent

import (
	"os"
	"path/filepath"
	"testing"

	"clara/pkg/appwire"
	"clara/pkg/tool/fs/host"
	"clara/pkg/util/errs"
)

func TestVerifiedRemovalRequiresMetadata(t *testing.T) {
	root := t.TempDir()
	files, err := host.New(root)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(root, "source")
	if err := os.WriteFile(name, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	request := appwire.DesktopRequest{Method: "remove.verified", Path: "source", Recursive: true}
	if _, err := execute(t.Context(), files, request, nil); !errs.IsCode(err, errs.CodeInvalidArgument) {
		t.Fatalf("missing metadata: %v", err)
	}
	if data, err := os.ReadFile(name); err != nil || string(data) != "original" {
		t.Fatalf("source changed: %q, %v", data, err)
	}
}
