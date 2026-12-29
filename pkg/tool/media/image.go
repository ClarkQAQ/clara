// Package media defines shared tool inputs independent of provider and storage.
package media

import (
	"context"
	"strings"

	"clara/pkg/tool"
)

const ImageName = "clara__image__generate"

type ImageInput struct {
	Prompt string `json:"prompt" minLength:"1" description:"Describe the image or the desired edits."`
	Path   string `json:"path,omitempty" description:"Optional reference image path for editing."`
	Size   string `json:"size,omitempty" description:"Requested size as WIDTHxHEIGHT. Omit for the provider's default dimensions."`
}

func Image(generate func(context.Context, ImageInput) (string, error)) tool.Tool {
	return tool.Func(tool.Definition{Name: ImageName, Description: "Generate one image, or supply a reference image to edit. Returns the saved PNG file path.", Effects: []tool.Effect{tool.EffectNetwork, tool.EffectWrite}, OutputSchema: tool.TextSchema()}, func(ctx context.Context, in ImageInput) (tool.Result, error) {
		if strings.TrimSpace(in.Prompt) == "" {
			return tool.ErrorResult("A prompt is required."), nil
		}
		path, err := generate(ctx, in)
		if err != nil {
			return tool.Result{}, err
		}
		return tool.TextResult(path), nil
	})
}
