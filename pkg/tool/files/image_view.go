package files

import (
	"context"
	"encoding/json"
	"fmt"

	"clara/pkg/tool"
	clarafs "clara/pkg/tool/fs"
	claraimage "clara/pkg/tool/fs/image"
)

// ImageSchema describes the inline image block returned to scripts.
func ImageSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"type":{"const":"image"},"data":{"type":"string","description":"Base64. Pass the whole block to image(block)."},"mimeType":{"type":"string"},"note":{"type":"string"}},"required":["type","data","mimeType","note"],"additionalProperties":false}`)
}

// Images provides image tools over one filesystem.
type Images struct {
	FS      clarafs.FS
	Options claraimage.Options
}

// NewImages creates an image tool set.
func NewImages(storage clarafs.FS, options claraimage.Options) *Images {
	return &Images{FS: storage, Options: options}
}

// All returns the image tools.
func (s *Images) All() []tool.Tool {
	return []tool.Tool{s.View()}
}

func (s *Images) View() tool.Tool {
	files := New(s.FS)
	files.ImageOptions = s.Options
	return files.View()
}

// View resolves paths like Read and applies the configured image limits.
func (s *Files) View() tool.Tool {
	type input struct {
		Path string `json:"path" description:"path of one static image"`
	}
	return tool.Func(tool.Definition{
		Name:         "view",
		Description:  "Inspect a photo, screenshot or diagram. Use one static image per call.",
		OutputSchema: ImageSchema(),
		Effects:      []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in input) (tool.Result, error) {
		target, _, err := s.existingPath(ctx, in.Path)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		view, err := claraimage.Load(ctx, s.service.FS, target, s.ImageOptions)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		caption := fmt.Sprintf("%s (%s, %s, %d bytes)", target, view.MIME, view.Dimensions(), len(view.Data))
		return tool.MediaResult(caption, view.Data, view.MIME), nil
	})
}
