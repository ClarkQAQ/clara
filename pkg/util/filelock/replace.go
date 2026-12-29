package filelock

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Replace writes a complete file and checks for concurrent edits before publishing it.
// Callers serialize cooperating writers with Acquire. A nil snapshot means no file.
func Replace(ctx context.Context, path string, snapshot, data []byte) error {
	if bytes.Equal(snapshot, data) {
		return nil
	}
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err := errors.Join(err, file.Sync(), file.Close(), ctx.Err()); err != nil {
		return err
	}
	if snapshot == nil {
		return os.Link(file.Name(), path)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, snapshot) {
		return fmt.Errorf("%s changed while saving", path)
	}
	return os.Rename(file.Name(), path)
}
