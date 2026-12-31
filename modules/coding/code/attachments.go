package coding

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	claraimage "clara/pkg/tool/fs/image"
)

func ImagePaths(text string, cwd ...string) ([]string, bool, error) {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return nil, false, nil
	}
	// A single existing path can contain spaces without shell quoting.
	if path, err := imagePath(raw); err == nil {
		target := path
		if !filepath.IsAbs(target) && len(cwd) > 0 {
			target = filepath.Join(cwd[0], target)
		}
		if _, err := os.Stat(target); err == nil && imageExtension(path) {
			return []string{path}, true, nil
		}
	}
	var parts []string
	var current strings.Builder
	var quote rune
	escaped := false
	for _, r := range raw {
		if escaped {
			current.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && quote != '\'' && runtime.GOOS != "windows" {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				current.WriteRune(r)
			}
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			continue
		}
		if unicode.IsSpace(r) {
			if current.Len() > 0 {
				parts = append(parts, current.String())
				current.Reset()
			}
		} else {
			current.WriteRune(r)
		}
	}
	if escaped || quote != 0 {
		return nil, false, nil
	}
	if current.Len() > 0 {
		parts = append(parts, current.String())
	}
	if len(parts) == 0 {
		return nil, false, nil
	}
	var paths []string
	for _, part := range parts {
		path, err := imagePath(part)
		if err != nil {
			return nil, true, err
		}
		if !imageExtension(path) {
			return nil, false, nil
		}
		paths = append(paths, path)
	}
	return paths, true, nil
}
func imageExtension(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".tif", ".tiff":
		return true
	}
	return false
}
func imagePath(raw string) (string, error) {
	path := strings.Trim(raw, "\"'")
	if strings.HasPrefix(path, "file://") {
		u, err := url.Parse(path)
		if err != nil || u.Path == "" || u.User != nil || u.Port() != "" {
			return "", errors.New("invalid file:// image path")
		}
		path = u.Path
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			if runtime.GOOS != "windows" {
				return "", errors.New("only local file:// image paths are supported")
			}
			path = "//" + u.Host + path
		} else if runtime.GOOS == "windows" && len(path) >= 4 && path[0] == '/' && path[2] == ':' && path[3] == '/' {
			path = path[1:]
		}
	}
	if strings.HasPrefix(path, "~/") || runtime.GOOS == "windows" && strings.HasPrefix(path, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, path[2:])
	}
	return path, nil
}
func LoadAttachment(ctx context.Context, home, cwd, path string, limits setting.Images) (session.Attachment, error) {
	path, err := imagePath(path)
	if err != nil {
		return session.Attachment{}, err
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	limits = limits.Defaults()
	info, err := os.Stat(path)
	if err != nil {
		return session.Attachment{}, err
	}
	if !info.Mode().IsRegular() {
		return session.Attachment{}, errors.New("image must be a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return session.Attachment{}, fmt.Errorf("cannot open image %s: %w", path, err)
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return session.Attachment{}, err
	}
	if !info.Mode().IsRegular() {
		return session.Attachment{}, errors.New("image must be a regular file")
	}
	if err := ctx.Err(); err != nil {
		return session.Attachment{}, err
	}
	data, err := io.ReadAll(io.LimitReader(file, limits.MaxSourceBytes+1))
	if err != nil {
		return session.Attachment{}, err
	}
	return AttachBytes(ctx, home, filepath.Base(path), data, limits)
}
func (c *Conversation) ImageLimits() setting.Images {
	return c.CurrentConfig().ImagesFor(c.Store.Meta().Model)
}

func imageOptions(limits setting.Images) claraimage.Options {
	return claraimage.Options{
		MaxBytes: limits.MaxSourceBytes, MaxPixels: limits.MaxDecodePixels, MaxEncodedBytes: int64(limits.RequestBytes / 4 * 3), MaxDimension: limits.MaxDimension, MaxOutputPixels: limits.MaxPixels,
	}
}

func AttachBytes(ctx context.Context, home, name string, data []byte, limits setting.Images) (session.Attachment, error) {
	if err := ctx.Err(); err != nil {
		return session.Attachment{}, err
	}
	limits = limits.Defaults()
	view, err := claraimage.Normalize(data, name, imageOptions(limits))
	if err != nil {
		return session.Attachment{}, err
	}
	if err := ctx.Err(); err != nil {
		return session.Attachment{}, err
	}
	if limits.ExceedsTotalBytes(len(view.Data)) {
		return session.Attachment{}, errors.New("normalized image exceeds the attachment byte limit")
	}
	return session.SaveAttachment(home, session.Attachment{Filename: name, MediaType: view.MIME, Width: view.Width, Height: view.Height}, view.Data)
}

// CheckDraftImages accounts for stored sizes without loading every image on each edit.
func CheckDraftImages(home string, limits setting.Images, groups ...[]session.Attachment) error {
	var count, total int
	for _, items := range groups {
		count += len(items)
		if limits.ExceedsAttachmentCount(count) {
			return errors.New("too many image attachments")
		}
		if limits.MaxTotalBytes <= 0 {
			continue
		}
		for _, item := range items {
			size := item.Size
			if size <= 0 {
				file, err := item.File(home)
				if err != nil {
					return err
				}
				size = len(file.Data)
			}
			total += size
			if limits.ExceedsTotalBytes(total) {
				return errors.New("images exceed the total attachment byte limit")
			}
		}
	}
	return nil
}

type imageBatch struct {
	limits       setting.Images
	count, total int
}

func (b *imageBatch) prepare(ctx context.Context, file model.FilePart, stored bool) (model.FilePart, error) {
	if err := ctx.Err(); err != nil {
		return model.FilePart{}, err
	}
	b.count++
	if b.limits.ExceedsAttachmentCount(b.count) {
		return model.FilePart{}, errors.New("too many image attachments")
	}
	if stored && int64(len(file.Data)) > b.limits.MaxSourceBytes {
		return model.FilePart{}, fmt.Errorf("image is larger than %d bytes", b.limits.MaxSourceBytes)
	}
	// Only the content-addressed store can supply an already normalized image.
	// Read its header instead of trusting metadata sent by an ACP client.
	if stored {
		cfg, format, err := image.DecodeConfig(bytes.NewReader(file.Data))
		if err != nil {
			return model.FilePart{}, err
		}
		stored = (format == "jpeg" || format == "png") && max(cfg.Width, cfg.Height) <= b.limits.MaxDimension &&
			int64(cfg.Width)*int64(cfg.Height) <= min(b.limits.MaxPixels, b.limits.MaxDecodePixels)
		file.MediaType = "image/" + format
	}
	if !stored {
		view, err := claraimage.Normalize(file.Data, file.Filename, imageOptions(b.limits))
		if err != nil {
			return model.FilePart{}, err
		}
		file.Data, file.MediaType = view.Data, view.MIME
	}
	b.total += len(file.Data)
	if b.limits.ExceedsTotalBytes(b.total) {
		return model.FilePart{}, errors.New("images exceed the total attachment byte limit")
	}
	return file, ctx.Err()
}

func attachmentFiles(ctx context.Context, home string, attachments []session.Attachment, limits setting.Images) ([]model.FilePart, error) {
	batch := imageBatch{limits: limits.Defaults()}
	files := make([]model.FilePart, len(attachments))
	for i, a := range attachments {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, err := a.File(home)
		if err != nil {
			return nil, err
		}
		files[i], err = batch.prepare(ctx, file, true)
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

func (c *Conversation) prepareAttachments(ctx context.Context, saved []session.Attachment) ([]model.FilePart, error) {
	if len(saved) == 0 {
		return nil, nil
	}
	if !c.SupportsImages() {
		return nil, errors.New("this model does not support image inputs; remove images or switch models")
	}
	cfg := c.CurrentConfig()
	return attachmentFiles(ctx, cfg.Home, saved, cfg.ImagesFor(c.Store.Meta().Model))
}

// Measure excludes media bytes. User images are binary, while tool results
// already carry their wire representation.
func exceedsImageBudget(messages []model.Message, definitions []model.ToolInfo, limits setting.Images) bool {
	size, count := 0, 0
	for _, message := range messages {
		for _, part := range message.Content {
			if file, ok := model.AsMessagePart[model.FilePart](part); ok && strings.HasPrefix(file.MediaType, "image/") {
				size += base64.StdEncoding.EncodedLen(len(file.Data))
				count++
			}
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
				if media, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](result.Output); ok {
					for _, file := range media.Parts() {
						if strings.HasPrefix(file.MediaType, "image/") {
							size += len(file.Data)
							count++
						}
					}
				}
			}
		}
	}
	if count == 0 || limits.RequestBytes <= 0 {
		return false
	}
	if limits.ExceedsAttachmentCount(count) || size > limits.RequestBytes {
		return true
	}
	estimate, err := prompt.Measure("", messages, definitions)
	return err == nil && estimate.Bytes > limits.RequestBytes-size
}
