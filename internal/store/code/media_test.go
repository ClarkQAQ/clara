package code

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestLargeAttachmentRoundTripAndIntegrity(t *testing.T) {
	home := t.TempDir()
	data := bytes.Repeat([]byte{'x'}, (16<<20)+1)
	a, err := SaveAttachment(home, Attachment{Filename: "large.png"}, data)
	if err != nil {
		t.Fatal(err)
	}
	file, err := a.File(home)
	if err != nil || a.Size != len(data) || !bytes.Equal(file.Data, data) {
		t.Fatal("stored image was truncated or rejected", err)
	}
	if err := os.WriteFile(filepath.Join(home, "attachments", a.Hash), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.File(home); err == nil {
		t.Fatal("corrupted attachment was returned")
	}
	if _, err := SaveAttachment(home, Attachment{}, nil); err == nil {
		t.Fatal("empty attachment accepted")
	}
}
