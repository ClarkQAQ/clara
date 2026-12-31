package code

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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
	if err != nil {
		return "", commandLogError(a, err)
	}
	return string(data), nil
}

func commandLogError(a ToolActivity, err error) error {
	if errors.Is(err, os.ErrNotExist) && a.OutputBytes == 0 && (a.Active() || a.OutputKnown) {
		return nil
	}
	return errors.New("full command output unavailable")
}

var ErrOutputOffset = errors.New("invalid output byte offset")

// CommandOutputPage reads a UTF-8 page and the current byte count. An active
// log can grow between requests, independently of the activity snapshot.
func CommandOutputPage(ctx context.Context, home string, a ToolActivity, offset, limit int) (string, int, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	var path string
	if a.OutputRef == "" {
		path = commandLog(home, a.ID)
	} else {
		var err error
		path, err = blobFile(filepath.Join(home, "outputs"), a.OutputRef, 0)
		if err != nil {
			return "", 0, err
		}
	}
	file, err := os.Open(path)
	if err != nil {
		if a.OutputRef == "" {
			err = commandLogError(a, err)
			if err == nil && offset != 0 {
				err = ErrOutputOffset
			}
		}
		return "", 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", 0, err
	}
	total := int(info.Size())
	if offset < 0 || offset > total {
		return "", 0, ErrOutputOffset
	}
	n := min(total-offset, max(utf8.UTFMax, limit))
	end := offset + n
	if end < total {
		end++ // Look ahead one byte to detect a split character.
	}
	var text string
	if a.OutputRef == "" {
		data := make([]byte, end-offset)
		_, err = file.ReadAt(data, int64(offset))
		text = string(data)
	} else {
		text, err = readOutputBlocks(ctx, file, info, a.OutputRef, offset, end)
	}
	if err != nil {
		return "", 0, err
	}
	if text != "" && !utf8.RuneStart(text[0]) {
		return "", 0, ErrOutputOffset
	}
	for n < len(text) && !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n], total, nil
}

// Remember only the last immutable output's block digests. A different file
// triggers a streaming verification against the original content address.
var lastOutputChecks atomic.Pointer[outputChecks]

type outputChecks struct {
	ref    string
	info   os.FileInfo
	blocks [][sha256.Size]byte
}

func readOutputBlocks(ctx context.Context, file io.ReaderAt, info os.FileInfo, ref string, start, end int) (string, error) {
	// A digest per 32 KiB adds about 0.1% metadata and bounds page overread.
	const blockSize = 32 << 10
	total := int(info.Size())
	first, last := start-start%blockSize, end
	checks := lastOutputChecks.Load()
	verifyAll := checks == nil || checks.ref != ref || checks.info.Size() != info.Size() ||
		!checks.info.ModTime().Equal(info.ModTime()) || !os.SameFile(checks.info, info)
	if verifyAll {
		first, last = 0, total
		checks = &outputChecks{ref: ref, info: info}
	}
	digest := sha256.New()
	buf := make([]byte, min(blockSize, total))
	var page strings.Builder
	page.Grow(end - start)
	for pos := first; pos < last; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		block := buf[:min(blockSize, total-pos)]
		if _, err := file.ReadAt(block, int64(pos)); err != nil {
			return "", err
		}
		sum := sha256.Sum256(block)
		if verifyAll {
			digest.Write(block)
			checks.blocks = append(checks.blocks, sum)
		} else if sum != checks.blocks[pos/blockSize] {
			return "", fmt.Errorf("blob %s is corrupted", ref)
		}
		if left, right := max(start-pos, 0), min(end-pos, len(block)); left < right {
			page.Write(block[left:right])
		}
		pos += len(block)
	}
	if verifyAll {
		if hex.EncodeToString(digest.Sum(nil)) != ref {
			return "", fmt.Errorf("blob %s is corrupted", ref)
		}
		lastOutputChecks.Store(checks)
	}
	return page.String(), nil
}

const commandPreviewBytes = 16 << 10

func commandTail(text string, size int) string {
	start := max(0, len(text)-size)
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[start:]
}

// CommandPreview keeps a small independent tail. The blob and running log retain all bytes.
func CommandPreview(text string) string {
	return strings.Clone(commandTail(text, commandPreviewBytes))
}

func (a *ToolActivity) AppendOutput(offset int64, text string) {
	if offset < a.OutputBytes {
		text = text[min(int64(len(text)), a.OutputBytes-offset):]
	}
	a.OutputBytes = max(offset, a.OutputBytes) + int64(len(text))
	if len(text) >= commandPreviewBytes {
		a.Output = CommandPreview(text)
	} else {
		a.Output = commandTail(a.Output, commandPreviewBytes-len(text)) + text
	}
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
