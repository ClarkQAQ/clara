package code

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"clara/internal/filelock"
)

var errInputHistoryMalformed = errors.New("history.jsonl contains malformed records; valid entries were retained")

// InputHistoryEntry is local composer history, independent of model/session turns.
type InputHistoryEntry struct {
	SessionID   string       `json:"session_id"`
	Timestamp   time.Time    `json:"ts,omitzero"`
	Text        string       `json:"text"`
	Kind        string       `json:"kind,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

func ReadInputHistory(home string) ([]InputHistoryEntry, error) {
	file, err := openInputHistory(filepath.Join(home, "history.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("history.jsonl must be a regular file")
	}
	reader := bufio.NewReader(io.LimitReader(file, info.Size()))
	var entries []InputHistoryEntry
	invalid := false
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		if len(bytes.TrimSpace(line)) > 0 {
			var entry InputHistoryEntry
			if json.Unmarshal(line, &entry) != nil {
				invalid = true
			} else if entry.Text != "" || len(entry.Attachments) > 0 {
				entries = append(entries, entry)
			}
		}
		if err == io.EOF {
			break
		}
	}
	if invalid {
		return entries, errInputHistoryMalformed
	}
	return entries, nil
}

func AppendInputHistory(ctx context.Context, home string, entry InputHistoryEntry) error {
	if entry.Text == "" && len(entry.Attachments) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(home, 0700); err != nil {
		return err
	}
	lock, err := filelock.Acquire(ctx, filepath.Join(home, "history.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	path := filepath.Join(home, "history.jsonl")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		return errors.Join(err, file.Close())
	}
	if !info.Mode().IsRegular() {
		return errors.Join(errors.New("history.jsonl must be a regular file"), file.Close())
	}
	if info.Size() > 0 {
		var last [1]byte
		if _, err := file.ReadAt(last[:], info.Size()-1); err != nil {
			return errors.Join(err, file.Close())
		}
		if last[0] != '\n' {
			if err := file.Close(); err != nil {
				return err
			}
			return repairInputHistory(home, entry)
		}
	}
	return errors.Join(json.NewEncoder(file).Encode(entry), file.Sync(), file.Close())
}

// Recover a torn final record without losing valid earlier lines.
func repairInputHistory(home string, entry InputHistoryEntry) error {
	entries, err := ReadInputHistory(home)
	if err != nil && !errors.Is(err, errInputHistoryMalformed) {
		return err
	}
	file, err := os.CreateTemp(home, ".history-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	for _, item := range append(entries, entry) {
		if err := encoder.Encode(item); err != nil {
			return errors.Join(err, file.Close())
		}
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(home, "history.jsonl"))
}
