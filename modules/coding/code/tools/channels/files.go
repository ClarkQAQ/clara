package channels

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"clara/internal/selected/media/cloud"
	"clara/internal/selected/settings/code"
	"clara/pkg/tool"
	"clara/pkg/tool/media"
	"clara/pkg/tool/ocr"
	"clara/pkg/tool/sdcpp"
)

func (w workspace) read(ctx context.Context, path string) (string, []byte, error) {
	if path == "" {
		return "", nil, errors.New("an input path is required")
	}
	resolved, err := w.fs.ResolvePath(path)
	if err != nil {
		return "", nil, err
	}
	data, err := w.fs.ReadFile(ctx, resolved, 0)
	if err == nil && len(data) == 0 {
		return "", nil, errors.New("empty input file")
	}
	return filepath.Base(resolved.String()), data, err
}

func (w workspace) save(ctx context.Context, pattern string, data []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", errors.New("the channel returned no file")
	}
	dir := filepath.Join(w.catalog.config.Home, "outputs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func (w workspace) image(ch *setting.Channel) tool.Tool {
	return media.Image(func(ctx context.Context, in media.ImageInput) (string, error) {
		var data []byte
		var err error
		if in.Path != "" {
			in.Path, data, err = w.read(ctx, in.Path)
			if err != nil {
				return "", err
			}
		}
		if ch != nil {
			if ch.Provider != "" && ch.Provider != "sdcpp" {
				return "", fmt.Errorf("unknown image provider %q", ch.Provider)
			}
			client := sdcpp.Client{Endpoint: ch.Endpoint, Key: ch.APIKey, Model: ch.Model}
			data, err = client.Generate(ctx, in.Prompt, in.Size, data)
		} else {
			out, callErr := w.call(ctx, media.ImageName, in, data)
			data, err = out.File, callErr
		}
		if err != nil {
			return "", err
		}
		return w.save(ctx, "image-*.png", data)
	})
}

func (w workspace) document(ch *setting.Channel) tool.Tool {
	batch := w.catalog.cloud.OCRPages
	timeout := w.catalog.timeout(ch, w.catalog.cloud.OCRTimeout)
	if ch != nil {
		batch = mediaconfig.OCRPages
	}
	type key struct {
		digest        [32]byte
		name, purpose string
	}
	type entry struct {
		done  chan struct{}
		pages []ocr.Page
		err   error
	}
	var cache sync.Map
	return ocr.Tool(batch, timeout, func(ctx context.Context, in ocr.Input) ([]ocr.Page, int, error) {
		name, data, err := w.read(ctx, in.Path)
		if err != nil {
			return nil, 0, err
		}
		k := key{sha256.Sum256(data), name, in.Purpose}
		value, loaded := cache.LoadOrStore(k, &entry{done: make(chan struct{})})
		result := value.(*entry)
		if !loaded {
			defer close(result.done)
			if ch != nil {
				client, err := ocr.New(ch.Provider, ch.Endpoint, ch.APIKey)
				if err != nil {
					result.err = err
				} else {
					result.pages, result.err = client.Recognize(ctx, ocr.Request{Name: name, Purpose: in.Purpose, Data: data, Timeout: timeout})
				}
			} else {
				out, err := w.call(ctx, ocr.ToolName, ocr.Input{Path: name, Purpose: in.Purpose}, data)
				if err == nil {
					err = json.Unmarshal([]byte(out.Output.Content), &result.pages)
				}
				result.err = err
			}
			if result.err != nil {
				cache.Delete(k)
			}
		} else {
			select {
			case <-ctx.Done():
				return nil, 0, ctx.Err()
			case <-result.done:
			}
		}
		return result.pages, batch, result.err
	})
}
