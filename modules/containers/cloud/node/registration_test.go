package node

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/samber/do/v2"
)

func TestWorkerRegistration(t *testing.T) {
	root := t.TempDir()
	i := do.New()
	Register(i, root)
	w, err := do.Invoke[*Worker](i)
	if err != nil {
		t.Fatal(err)
	}
	if w != do.MustInvoke[*Worker](i) {
		t.Error("scope returned different workers")
	}
	w.Close()
	if w.ctx.Err() == nil {
		t.Error("worker still running after close")
	}

	path := filepath.Join(root, "file")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	broken := do.New()
	Register(broken, path)
	if unexpected, err := do.Invoke[*Worker](broken); err == nil {
		unexpected.Close()
		t.Fatal("accepted a regular file as the node directory")
	}
}
