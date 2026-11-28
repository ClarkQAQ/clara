package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/id"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	imagefile "clara-code/pkg/tool/fs/image"
)

const (
	imageViewToolName     = "image_view"
	imageViewResultPrefix = "image-view-result:"
	imageViewCacheBytes   = 6 << 20
)

type imageViewResult struct {
	source  agentfs.ImageSource
	part    model.FilePart
	caption string
}

// Image tools keep normalized pixels and source paths in the calling Agent's memory.
type imageViewSession struct {
	files       agentfs.Files
	mu          sync.Mutex
	results     map[string]imageViewResult
	order       []string
	bytes       int
	privateUsed atomic.Bool
}

func newImageViewSession(files agentfs.Files) *imageViewSession {
	return &imageViewSession{files: files, results: make(map[string]imageViewResult)}
}

func (v *imageViewSession) appendTool(items []tool.Tool, language model.LanguageModel) []tool.Tool {
	if _, _, supported := imageModelLimits(language); !supported {
		return items
	}
	type input struct {
		Path string `json:"path" description:"One image path, absolute or relative to the current workspace."`
	}
	item := tool.Func(tool.Definition{
		Name: imageViewToolName, Description: prompts.MustRender("tool-image_view", nil),
		Effects: []tool.Effect{tool.EffectRead},
	}, func(ctx context.Context, in input) (tool.Result, error) {
		return v.open(entstore.WithoutDebugLogging(ctx), in.Path)
	})
	return append(slices.Clone(items), item)
}

func (v *imageViewSession) open(ctx context.Context, path string) (tool.Result, error) {
	source, err := v.files.ReadImageSource(ctx, path, imagefile.DefaultMaxBytes)
	if err != nil {
		if ctx.Err() != nil {
			return tool.Result{}, ctx.Err()
		}
		if errors.Is(err, agentfs.ErrImageSourceTooLarge) {
			return tool.ErrorResult("The source exceeds the image size limit."), nil
		}
		return tool.ErrorResult("The image file cannot be opened. Check the path and your access."), nil
	}
	if source.Sensitive {
		v.privateUsed.Store(true)
	}
	image, err := normalizeInputImage(source.Data, source.Name, http.DetectContentType(source.Data))
	if err != nil {
		return tool.ErrorResult("The file could not be decoded as a supported image."), nil
	}
	if len(image.Data) > imageViewCacheBytes {
		return tool.ErrorResult("The normalized image exceeds the image size limit."), nil
	}
	if ctx.Err() != nil {
		return tool.Result{}, ctx.Err()
	}
	source.Data = nil
	view := imageViewResult{
		source:  source,
		part:    model.FilePart{Filename: source.Name, MediaType: image.MIME, Data: image.Data},
		caption: fmt.Sprintf("Source image at %q (%s, %dx%d).", source.Canonical, image.MIME, image.Width, image.Height),
	}
	key := id.New("image")
	v.mu.Lock()
	for len(v.order) >= inputImageMaxCount || v.bytes+len(view.part.Data) > imageViewCacheBytes {
		expired := v.order[0]
		v.bytes -= len(v.results[expired].part.Data)
		delete(v.results, expired)
		v.order = v.order[1:]
	}
	v.results[key] = view
	v.order = append(v.order, key)
	v.bytes += len(view.part.Data)
	v.mu.Unlock()

	result := tool.TextResult("Image opened for this turn.")
	result.Metadata = imageViewResultPrefix + key
	return result, nil
}

func (v *imageViewSession) project(ctx context.Context, request requestPrompt, language model.LanguageModel, messages []model.Message) ([]model.Message, bool) {
	var budget *inputImageBudget
	var out []model.Message
	var viewed []imageViewResult
	for i := len(messages) - 1; i >= 0; i-- {
		var parts []model.MessagePart
		for n := len(messages[i].Content) - 1; n >= 0; n-- {
			result, ok := model.AsMessagePart[model.ToolResultPart](messages[i].Content[n])
			if !ok || !strings.HasPrefix(result.ClientMetadata, imageViewResultPrefix) {
				continue
			}
			if budget == nil {
				limits := budgetInputImages(language, request, messages)
				budget = &limits
			}
			image, reason := v.resolve(ctx, strings.TrimPrefix(result.ClientMetadata, imageViewResultPrefix), budget)
			if reason != "" {
				result.Output = model.ToolResultOutputContentError{Error: errors.New(reason)}
			} else {
				image.caption = fmt.Sprintf("Result of image_view call %q. %s", result.ToolCallID, image.caption)
				viewed = append(viewed, image)
			}
			result.ClientMetadata = ""
			if parts == nil {
				parts = slices.Clone(messages[i].Content)
			}
			parts[n] = result
		}
		if parts != nil {
			if out == nil {
				out = slices.Clone(messages)
			}
			out[i].Content = parts
		}
	}
	if out == nil {
		return messages, false
	}
	if len(viewed) == 0 {
		return out, false
	}

	// Append the images after all tool results, preserving every protocol's call/result pairing.
	images := model.Message{Role: model.MessageRoleUser}
	for _, image := range slices.Backward(viewed) {
		images.Content = append(images.Content, model.TextPart{Text: image.caption}, image.part)
	}
	return append(out, images), true
}

func (v *imageViewSession) resolve(ctx context.Context, key string, budget *inputImageBudget) (imageViewResult, string) {
	if !budget.supported {
		return imageViewResult{}, "The current model does not accept image inputs."
	}
	v.mu.Lock()
	image, ok := v.results[key]
	v.mu.Unlock()
	const unavailable = "The image is unavailable. Call image_view again if you still have access."
	if !ok {
		return imageViewResult{}, unavailable
	}
	nextBudget := *budget
	if !nextBudget.take(image.part) {
		return imageViewResult{}, "The image exceeds the remaining model request budget."
	}
	if err := v.files.ValidateImageSource(entstore.WithoutDebugLogging(ctx), image.source, imagefile.DefaultMaxBytes); err != nil {
		return imageViewResult{}, unavailable
	}
	*budget = nextBudget
	return image, ""
}

func redactImageReasoning(messages []model.Message, from int) []model.Message {
	isReasoning := func(part model.MessagePart) bool { return part != nil && part.GetType() == model.ContentTypeReasoning }
	var out []model.Message
	for i := from; i < len(messages); i++ {
		message := messages[i]
		if slices.ContainsFunc(message.Content, isReasoning) {
			if out == nil {
				out = append(make([]model.Message, 0, len(messages)), messages[:i]...)
			}
			message.Content = slices.DeleteFunc(slices.Clone(message.Content), isReasoning)
			if len(message.Content) == 0 {
				continue
			}
		}
		if out != nil {
			out = append(out, message)
		}
	}
	if out == nil {
		return messages
	}
	return out
}

func redactImageCalls(messages []model.Message) []model.Message {
	var out []model.Message
	for i, message := range messages {
		var parts []model.MessagePart
		for n, part := range message.Content {
			call, ok := model.AsMessagePart[model.ToolCallPart](part)
			if !ok || call.ToolName != imageViewToolName || call.Input == "{}" {
				continue
			}
			if parts == nil {
				parts = slices.Clone(message.Content)
			}
			call.Input = "{}"
			parts[n] = call
		}
		if parts != nil {
			if out == nil {
				out = slices.Clone(messages)
			}
			out[i].Content = parts
		}
	}
	if out == nil {
		return messages
	}
	return out
}
