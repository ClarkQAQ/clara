package code

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"

	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/model"
)

const blobPrefix = "clara-blob:"

type Attachment struct {
	Hash                string `json:"hash"`
	Filename            string `json:"filename"`
	MediaType           string `json:"media_type"`
	Width, Height, Size int
}

func SaveAttachment(home string, a Attachment, data []byte) (Attachment, error) {
	hash, err := putMedia(home, data)
	if err != nil {
		return Attachment{}, err
	}
	a.Hash = hash
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		a.Width = cfg.Width
		a.Height = cfg.Height
	}
	a.Size = len(data)
	a.Filename = filepath.Base(a.Filename)
	if a.Filename == "." || a.Filename == string(filepath.Separator) {
		a.Filename = "image"
	}
	return a, nil
}
func (a Attachment) File(home string) (model.FilePart, error) {
	data, err := getMedia(home, a.Hash)
	if err != nil {
		return model.FilePart{}, err
	}
	return model.FilePart{Filename: a.Filename, MediaType: a.MediaType, Data: data}, nil
}
func putMedia(home string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", errors.New("attachment is empty")
	}
	return putBlob(filepath.Join(home, "attachments"), data)
}

// Put and Get store immutable output alongside session media. A fork or a
// resumed conversation may still reference a previous session's output.
func (s *Store) Put(ctx context.Context, text string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return putBlob(filepath.Join(s.home, "outputs"), []byte(text))
}

func (s *Store) Get(ctx context.Context, ref string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	data, err := getBlob(filepath.Join(s.home, "outputs"), ref, 0)
	return string(data), err
}

func putBlob(dir string, data []byte) (string, error) {
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, hash)
	if _, err := os.Lstat(path); err == nil {
		if _, err := getBlob(dir, hash, int64(len(data))); err != nil {
			return "", err
		}
		return hash, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	file, err := os.CreateTemp(dir, ".blob-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		file.Close()
		return "", err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return "", err
	}
	return hash, os.Rename(file.Name(), path)
}
func getMedia(home, hash string) ([]byte, error) {
	return getBlob(filepath.Join(home, "attachments"), hash, 0)
}
func blobFile(dir, hash string, limit int64) (string, error) {
	if len(hash) != 64 {
		return "", errors.New("invalid blob reference")
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return "", errors.New("invalid blob reference")
	}
	path := filepath.Join(dir, hash)
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || limit > 0 && info.Size() > limit {
		return "", fmt.Errorf("blob %s is missing or invalid", hash)
	}
	return path, nil
}

func getBlob(dir, hash string, limit int64) ([]byte, error) {
	path, err := blobFile(dir, hash, limit)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != hash {
		return nil, fmt.Errorf("blob %s is corrupted", hash)
	}
	return data, nil
}

// The disk codec replaces image payloads only; Core and provider types stay unchanged.
func mediaJSON(home string, body []byte, restore bool) ([]byte, error) {
	// Text and opaque worker snapshots need no second JSON round trip.
	if !bytes.Contains(body, []byte(`"media_type"`)) {
		return body, nil
	}
	var tree any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&tree); err != nil {
		return nil, err
	}
	var walk func(any) error
	walk = func(node any) error {
		switch v := node.(type) {
		case []any:
			for _, item := range v {
				if err := walk(item); err != nil {
					return err
				}
			}
		case map[string]any:
			mime, _ := v["media_type"].(string)
			raw, ok := v["data"].(string)
			if ok && strings.HasPrefix(mime, "image/") && raw != "" {
				if restore && strings.HasPrefix(raw, blobPrefix) {
					data, err := getMedia(home, strings.TrimPrefix(raw, blobPrefix))
					if err != nil {
						return err
					}
					v["data"] = base64.StdEncoding.EncodeToString(data)
				} else if !restore && !strings.HasPrefix(raw, blobPrefix) {
					data, err := base64.StdEncoding.DecodeString(raw)
					if err != nil {
						return errors.New("invalid image encoding in session")
					}
					hash, err := putMedia(home, data)
					if err != nil {
						return err
					}
					v["data"] = blobPrefix + hash
				}
			}
			for _, item := range v {
				if err := walk(item); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(tree); err != nil {
		return nil, err
	}
	return json.Marshal(tree)
}
func SummaryMessages(messages []model.Message) []model.Message {
	out := make([]model.Message, len(messages))
	for i, m := range messages {
		out[i] = m
		out[i].Content = make([]model.MessagePart, 0, len(m.Content))
		for _, part := range m.Content {
			if file, ok := model.AsMessagePart[model.FilePart](part); ok && strings.HasPrefix(file.MediaType, "image/") {
				out[i].Content = append(out[i].Content, model.TextPart{Text: "[Image: " + file.Filename + "]"})
				continue
			}
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
				if media, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](result.Output); ok && strings.HasPrefix(media.MediaType, "image/") {
					result.Output = model.ToolResultOutputContentText{Text: media.TextWithPlaceholder("[Image tool output]")}
					part = result
				}
			}
			out[i].Content = append(out[i].Content, part)
		}
	}
	return out
}
func MediaBytes(messages []model.Message) int {
	n := 0
	for _, m := range messages {
		for _, part := range m.Content {
			if file, ok := model.AsMessagePart[model.FilePart](part); ok {
				n += len(file.Data)
			}
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
				if media, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](result.Output); ok {
					for _, part := range media.Parts() {
						n += len(part.Data)
					}
				}
			}
		}
	}
	return n
}

func (s *Store) SetRuntimeMode(mode string) error {
	if !core.ValidRuntime(mode) {
		return errors.New("invalid runtime mode")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Meta.ID == "" {
		s.data.Meta.RuntimeMode = mode
		return nil
	}
	next := s.data
	next.Meta.RuntimeMode = mode
	return s.commit(next)
}

func (s *Store) SetSelection(provider, name, agentEffort, planEffort string, runtime ...string) error {
	return s.SetResolvedSelection(appwire.Selection{Provider: provider, Model: name, Effort: agentEffort, PlanEffort: planEffort}, runtime...)
}

func (s *Store) SetResolvedSelection(sel appwire.Selection, runtime ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	if len(runtime) > 0 {
		if !core.ValidRuntime(runtime[0]) {
			return errors.New("invalid runtime mode")
		}
		next.Meta.RuntimeMode = runtime[0]
	}
	next.Meta.Provider = sel.Provider
	next.Meta.Model = sel.Model
	next.Meta.Cloud = sel.Cloud
	next.Meta.Effort = sel.Effort
	next.Meta.PlanEffort = sel.PlanEffort
	next.Meta.PlanModelDefault = sel.PlanModelDefault
	if sel.Provider != s.data.Meta.Provider || sel.Model != s.data.Meta.Model || sel.Cloud != s.data.Meta.Cloud {
		next.Meta.clearContextUsage()
	}
	return s.commit(next)
}

func (s *Store) SetPendingSelection(sel appwire.Selection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Meta.Provider != sel.Provider || s.data.Meta.Cloud != sel.Cloud {
		s.data.Meta.clearContextUsage()
	}
	s.data.Meta.Provider = sel.Provider
	s.data.Meta.Cloud = sel.Cloud
	s.data.Meta.PlanEffort = sel.PlanEffort
	s.data.Meta.PlanModelDefault = sel.PlanModelDefault
}

// InputAttachments restores the attachments of an undelivered draft.
func (s *Store) InputAttachments(message model.Message) ([]Attachment, error) {
	return attachmentsFrom(s.home, message)
}

func attachmentsFrom(home string, message model.Message) ([]Attachment, error) {
	var out []Attachment
	for _, part := range message.Content {
		if file, ok := model.AsMessagePart[model.FilePart](part); ok && strings.HasPrefix(file.MediaType, "image/") {
			a, err := SaveAttachment(home, Attachment{Filename: file.Filename, MediaType: file.MediaType}, file.Data)
			if err != nil {
				return nil, err
			}
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *Store) SetInitialModel(name, effort string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Meta.ID == "" {
		s.data.Meta.Model = name
		s.data.Meta.Effort = effort
	}
}
