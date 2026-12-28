package code

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Keep an append-only copy until the final immutable result is checkpointed.
// Interrupted commands retain the bytes delivered before the interruption.
func commandLog(home, id string) string {
	return filepath.Join(home, "outputs", fmt.Sprintf("running-%x", sha256.Sum256([]byte(id))))
}

func (s *Store) AppendCommandOutput(id string, offset int64, text string) error {
	path := commandLog(s.home, id)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err == nil {
		switch {
		case offset > info.Size():
			err = fmt.Errorf("missing command output at byte %d", info.Size())
		case offset+int64(len(text)) > info.Size():
			_, err = f.WriteString(text[info.Size()-offset:])
		}
	}
	return errors.Join(err, f.Close())
}

func (s *Store) FinishCommandOutput(id string) {
	_ = os.Remove(commandLog(s.home, id))
}

// CommandOutput resolves a visible activity, never a caller-supplied blob hash.
func CommandOutput(ctx context.Context, home string, a ToolActivity) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if a.OutputRef != "" {
		return (&Store{home: home}).Get(ctx, a.OutputRef)
	}
	data, err := os.ReadFile(commandLog(home, a.ID))
	if errors.Is(err, os.ErrNotExist) && a.OutputBytes == 0 && (a.Active() || a.OutputKnown) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("full command output unavailable")
	}
	return string(data), nil
}

// CommandPreview only bounds the live event. The blob and running log retain all bytes.
func CommandPreview(text string) string {
	start := max(0, len(text)-(16<<10))
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[start:]
}

func (a *ToolActivity) AppendOutput(offset int64, text string) {
	if offset < a.OutputBytes {
		text = text[min(int64(len(text)), a.OutputBytes-offset):]
	}
	a.OutputBytes = max(offset, a.OutputBytes) + int64(len(text))
	a.Output = CommandPreview(a.Output + text)
	a.OutputKnown = true
}

func (a ToolActivity) Code() string {
	if a.Name != "codemode" {
		return ""
	}
	var in struct{ Code string }
	if strings.HasPrefix(strings.TrimSpace(a.Arguments), "{") && json.Unmarshal([]byte(a.Arguments), &in) == nil {
		return in.Code
	}
	return a.Arguments
}
