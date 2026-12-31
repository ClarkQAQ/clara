package view

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"clara/internal/secret"
	"clara/internal/selected/chat/cloud/imagelimits"
	"clara/internal/selected/chat/cloud/prompting"
	"clara/internal/selected/chat/cloud/prompts"
	"clara/internal/selected/chat/cloud/redaction"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	store "clara/internal/store/cloud"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/id"
)

type ImageLifetime string

const (
	ImageTurn       ImageLifetime = "turn"
	ImageLoop       ImageLifetime = "loop"
	ImagePersistent ImageLifetime = "persistent"
)

type imageViewReference struct {
	Path     string `json:"path"`
	Revision string `json:"revision"`
}

type imageViewResult struct {
	source     agentfs.FileSource
	part       model.FilePart
	dimensions string
}

type cachedImageView struct {
	image         imageViewResult
	lifetime      ImageLifetime
	availableStep int
}

// Only the model request contains image pixels. History keeps sealed source references.
type Session struct {
	files       agentfs.Files
	Limits      imagelimits.Limits
	secrets     *secret.Box
	scope       string
	mu          sync.Mutex
	results     map[string]cachedImageView
	order       []string
	bytes       int
	step        int
	PrivateUsed atomic.Bool
}

func New(files agentfs.Files, secrets *secret.Box, conversation, task string, limits imagelimits.Limits) *Session {
	return &Session{files: files, Limits: limits, secrets: secrets, scope: "image-view\x00" + files.Account + "\x00" + conversation + "\x00" + task,
		results: make(map[string]cachedImageView)}
}

var imageReferenceSchema = json.RawMessage(`{"type":"object","properties":{"type":{"const":"image"},"reference":{"type":"string"},"text":{"type":"string"}},"required":["type","reference","text"],"additionalProperties":false}`)

func (v *Session) AppendTool(items []tool.Tool) []tool.Tool {
	if !v.Limits.Supported {
		return items
	}
	type input struct {
		Path     string        `json:"path" description:"One workspace image path or an image:// reference returned by view."`
		Lifetime ImageLifetime `json:"lifetime,omitempty" enum:"turn,loop,persistent" description:"turn: the next model step. loop: the current Agent Loop (default). persistent: later turns in this context."`
	}
	item := tool.Func(tool.Definition{
		Name: redaction.ImageViewToolName, OutputSchema: imageReferenceSchema, Description: prompts.MustRender("tool-view", nil) + v.Limits.Description(),
		Effects: []tool.Effect{tool.EffectRead},
	}, func(ctx context.Context, in input) (tool.Result, error) {
		return v.Open(store.WithoutDebugLogging(ctx), in.Path, in.Lifetime)
	})
	return append(slices.Clip(items), item)
}

func (v *Session) Open(ctx context.Context, path string, lifetime ImageLifetime) (tool.Result, error) {
	if lifetime == "" {
		lifetime = ImageLoop
	}
	var source agentfs.FileSource
	var err error
	key, reopen := strings.CutPrefix(path, redaction.ImageViewURI)
	if reopen {
		source, err = v.readReference(ctx, key)
	} else {
		source, err = v.files.ReadFileSource(ctx, path, 0)
	}
	if err != nil {
		if ctx.Err() != nil {
			return tool.Result{}, ctx.Err()
		}
		if errors.Is(err, agentfs.ErrFileSourceTooLarge) {
			return tool.ErrorResult(err.Error()), nil
		}
		return tool.ErrorResult("The image file cannot be opened. Check the path and your access."), nil
	}
	view, reason := v.normalize(source)
	if reason != "" {
		return tool.ErrorResult(reason), nil
	}
	if ctx.Err() != nil {
		return tool.Result{}, ctx.Err()
	}
	if !reopen {
		key, err = v.sealReference(source)
		if err != nil {
			return tool.Result{}, err
		}
		if key == "" && lifetime == ImagePersistent {
			return tool.ErrorResult("Persistent image references are unavailable."), nil
		}
	}

	return v.cacheResult(view, lifetime, key, "Image opened."), nil
}

// Key each tool result separately so reopening a source cannot extend an earlier result.
func (v *Session) cacheResult(view imageViewResult, lifetime ImageLifetime, reference, text string) tool.Result {
	cacheKey := id.New("image")
	v.mu.Lock()
	v.cache(cacheKey, cachedImageView{image: view, lifetime: lifetime, availableStep: v.step + 1})
	v.mu.Unlock()

	result := tool.TextResult(text)
	prefix := redaction.ImageViewResultPrefix
	result.Metadata = prefix + string(lifetime) + ":" + cacheKey + ":" + reference
	result.ScriptValue = map[string]string{"type": "image", "reference": result.Metadata, "text": text}
	return result
}

func (v *Session) normalize(source agentfs.FileSource) (imageViewResult, string) {
	if source.Sensitive {
		v.PrivateUsed.Store(true)
	}
	image, err := v.Limits.Normalize(source.Data, source.Name, int64(len(source.Data)), v.files.Store.Limits().ImagePixels)
	if err != nil {
		return imageViewResult{}, "The file could not be decoded as a supported image. " + err.Error()
	}
	source.Data = nil
	return imageViewResult{source: source, part: model.FilePart{Filename: source.Name, MediaType: image.MIME, Data: image.Data},
		dimensions: image.Dimensions()}, ""
}

func (v *Session) sealReference(source agentfs.FileSource) (string, error) {
	if v.secrets == nil {
		return "", nil
	}
	body, err := json.Marshal(imageViewReference{Path: source.Canonical, Revision: source.Revision})
	if err != nil {
		return "", err
	}
	sealed, err := v.secrets.SealText(v.scope, string(body))
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (v *Session) readReference(ctx context.Context, key string) (agentfs.FileSource, error) {
	sealed, err := base64.RawURLEncoding.DecodeString(key)
	if err != nil {
		return agentfs.FileSource{}, err
	}
	body, err := v.secrets.OpenText(v.scope, sealed)
	if err != nil {
		return agentfs.FileSource{}, err
	}
	var ref imageViewReference
	if err := json.Unmarshal([]byte(body), &ref); err != nil {
		return agentfs.FileSource{}, err
	}
	source, err := v.files.ReadFileSource(ctx, ref.Path, 0)
	if err != nil {
		return agentfs.FileSource{}, err
	}
	if source.Revision != ref.Revision {
		return agentfs.FileSource{}, blob.ErrVersionConflict
	}
	return source, nil
}

func (v *Session) cache(key string, view cachedImageView) {
	// Keep a request worth of decoded results. Evicted sources can be reopened by path or reference.
	for len(v.order) > 0 && v.bytes+len(view.image.part.Data) > v.Limits.RequestBytes() {
		expired := v.order[0]
		v.bytes -= len(v.results[expired].image.part.Data)
		delete(v.results, expired)
		v.order = v.order[1:]
	}
	v.results[key] = view
	v.order = append(v.order, key)
	v.bytes += len(view.image.part.Data)
}

func (v *Session) startStep(step int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.step = step
	if step == 0 {
		clear(v.results)
		v.order = nil
		v.bytes = 0
		return
	}
	v.order = slices.DeleteFunc(v.order, func(key string) bool {
		view := v.results[key]
		if view.lifetime != ImageTurn || view.availableStep >= step {
			return false
		}
		v.bytes -= len(view.image.part.Data)
		delete(v.results, key)
		return true
	})
}

// The returned map is non-nil when the request includes tool images. Only
// source-backed images have paths to deduplicate against input attachments.
func (v *Session) Project(ctx context.Context, request prompting.Request, step int, messages []model.Message) ([]model.Message, map[string]bool) {
	v.startStep(step)
	var budget *imagelimits.InputImageBudget
	var out []model.Message
	var viewed map[string]bool
	var batches map[int][]model.MessagePart
	end := len(messages)
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != model.MessageRoleTool {
			end = i
		}
		var parts []model.MessagePart
		for n := len(messages[i].Content) - 1; n >= 0; n-- {
			result, ok := model.AsMessagePart[model.ToolResultPart](messages[i].Content[n])
			if !ok {
				continue
			}
			media, inline := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](result.Output)
			inline = inline && (strings.HasPrefix(media.MediaType, "image/") || len(media.AdditionalImages) > 0)
			var meta core.ScriptMetadata
			if strings.Contains(result.ClientMetadata, `"script_images"`) {
				meta = core.ScriptDetails(result.ClientMetadata)
			}
			direct := strings.HasPrefix(result.ClientMetadata, redaction.ImageViewResultPrefix)
			if !inline && !direct && len(meta.Images) == 0 {
				continue
			}
			if budget == nil {
				remaining := v.Limits.Budget(request.Tools, toolImageCaptions(messages))
				budget = &remaining
			}
			var batch []model.MessagePart
			var paths []string
			var sent bool
			switch {
			case direct:
				image, reason, ref := v.resolveReference(ctx, result.ClientMetadata, budget)
				if reason == "" {
					batch = []model.MessagePart{model.TextPart{Text: image.caption(result.ToolCallID)}, image.part}
					paths = []string{image.source.Canonical}
				}
				result.Output = projectedImageResult(result.Output, reason, ref)
				result.ClientMetadata = ""
			case len(meta.Images) > 0:
				result.Output, batch, paths = v.projectScriptImages(ctx, result, meta, budget)
				result.ClientMetadata = ""
				if meta.Resumed {
					result.ClientMetadata = `{"script_resumed":true}`
				}
			default:
				result.Output, sent = v.ProjectInline(media, budget)
			}
			if sent || len(batch) > 0 {
				if viewed == nil {
					viewed = make(map[string]bool)
				}
				for _, path := range paths {
					viewed[path] = true
				}
			}
			if len(batch) > 0 {
				if batches == nil {
					batches = make(map[int][]model.MessagePart)
				}
				// The outer walk collects parallel results in reverse order.
				slices.Reverse(batch)
				batches[end] = append(batches[end], batch...)
			}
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
		return messages, nil
	}
	if len(batches) == 0 {
		return out, viewed
	}

	// Keep each image after the complete parallel result batch that produced it.
	projected := make([]model.Message, 0, len(out)+len(batches))
	for i, message := range out {
		projected = append(projected, message)
		if images := batches[i+1]; len(images) != 0 {
			slices.Reverse(images)
			projected = append(projected, model.Message{Role: model.MessageRoleUser, Content: images, Metadata: &model.MessageMetadata{Kind: "context"}})
		}
	}
	return projected, viewed
}

func (i imageViewResult) caption(callID string) string {
	return fmt.Sprintf("Result of view call %q. Source image at %q (%s, %s).", callID,
		i.source.Canonical, i.part.MediaType, i.dimensions)
}

func (v *Session) resolveReference(ctx context.Context, reference string, budget *imagelimits.InputImageBudget) (imageViewResult, string, string) {
	name := redaction.ImageViewToolName
	value, found := strings.CutPrefix(reference, redaction.ImageViewResultPrefix)
	if !found {
		return imageViewResult{}, "unknown image reference", ""
	}
	lifetime, key, ref := parseImageViewResult(value)
	image, reason := v.resolve(store.WithoutDebugLogging(ctx), name, lifetime, key, ref, budget)
	return image, reason, ref
}

// Resolve inline images and sealed references against the same budget in
// emission order. Only the projected request contains the resolved files.
func (v *Session) projectScriptImages(ctx context.Context, result model.ToolResultPart, meta core.ScriptMetadata, budget *imagelimits.InputImageBudget) (model.ToolResultOutputContent, []model.MessagePart, []string) {
	var text string
	var inline []model.ToolImage
	failed := false
	if media, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](result.Output); ok {
		text, inline = media.Text, media.Parts()
	} else if output, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Output); ok {
		text = output.Text
	} else if failure, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result.Output); ok && failure.Error != nil {
		text, failed = failure.Error.Error(), true
	}
	count := len(inline) + len(meta.Images)
	segments := model.SplitImageText(text, meta.ImageOffsets, count)
	interleaved := len(segments[0]) < len(text)
	var paths []string
	var batch []model.MessagePart
	var notes []string
	sent := false
	next := 0
	legacy := len(meta.InlineIndices) != len(inline)
	for i := range count {
		if interleaved && segments[i] != "" {
			batch = append(batch, model.TextPart{Text: segments[i]})
		}
		var image imageViewResult
		var reason, ref string
		if next < len(inline) && (legacy || meta.InlineIndices[next] == i || i-next == len(meta.Images)) {
			image.part, reason = v.inlineFile(inline[next], budget)
			next++
		} else {
			image, reason, ref = v.resolveReference(ctx, meta.Images[i-next], budget)
			if reason == "" {
				paths = append(paths, image.source.Canonical)
				batch = append(batch, model.TextPart{Text: image.caption(result.ToolCallID)})
			}
		}
		if ref != "" {
			notes = append(notes, fmt.Sprintf("Image %d reference: %s%s", i+1, redaction.ImageViewURI, ref))
		}
		if reason == "" {
			sent = true
			batch = append(batch, image.part)
			continue
		}
		failed = failed || reason != redaction.ImageViewExpired
		omission := fmt.Sprintf("Tool image %d omitted. %s", i+1, reason)
		if interleaved {
			batch = append(batch, model.TextPart{Text: omission})
		} else {
			notes = append(notes, omission)
		}
	}
	if interleaved {
		if segments[count] != "" {
			batch = append(batch, model.TextPart{Text: segments[count]})
		}
		if sent {
			text = fmt.Sprintf("Output of Code Mode call %q follows.", result.ToolCallID)
		} else {
			// A text-only result stays in the tool reply, including each omission.
			var lines []string
			for _, part := range batch {
				lines = append(lines, part.(model.TextPart).Text)
			}
			text, batch = strings.Join(lines, "\n"), nil
		}
	}
	if len(notes) > 0 {
		if text != "" {
			text += "\n"
		}
		text += strings.Join(notes, "\n")
	}
	if failed {
		return model.ToolResultOutputContentError{Error: errors.New(text)}, batch, paths
	}
	return model.ToolResultOutputContentText{Text: text}, batch, paths
}

func projectedImageResult(original model.ToolResultOutputContent, reason, ref string) model.ToolResultOutputContent {
	if ref == "" && reason == "" {
		return original
	}
	var reference string
	if ref != "" {
		reference = " Image reference: " + redaction.ImageViewURI + ref
	}
	switch reason {
	case "":
		return model.ToolResultOutputContentText{Text: "Image opened." + reference}
	case redaction.ImageViewExpired:
		return model.ToolResultOutputContentText{Text: reason + reference}
	default:
		return model.ToolResultOutputContentError{Error: errors.New(reason + reference)}
	}
}

func parseImageViewResult(value string) (ImageLifetime, string, string) {
	lifetime, rest, hasLifetime := strings.Cut(value, ":")
	if !hasLifetime {
		return ImageLoop, value, ""
	}
	key, reference, _ := strings.Cut(rest, ":")
	return ImageLifetime(lifetime), key, reference
}

func (v *Session) resolve(ctx context.Context, name string, lifetime ImageLifetime, key, ref string, budget *imagelimits.InputImageBudget) (imageViewResult, string) {
	if !budget.Supported {
		return imageViewResult{}, "The current model does not accept image inputs."
	}
	unavailable := "The image is unavailable. Call " + name + " again if you still have access."
	v.mu.Lock()
	view, cached := v.results[key]
	v.mu.Unlock()
	if cached {
		image := view.image
		nextBudget := *budget
		if !nextBudget.Take(image.part) {
			return imageViewResult{}, redaction.ImageOverBudget
		}
		if err := v.files.ValidateFileSource(ctx, image.source, 0); err != nil {
			return imageViewResult{}, unavailable
		}
		*budget = nextBudget
		return image, ""
	}
	if ref == "" {
		return imageViewResult{}, unavailable
	}
	if lifetime != ImagePersistent {
		return imageViewResult{}, redaction.ImageViewExpired
	}
	if budget.Count <= 0 || budget.WireBytes <= 0 {
		return imageViewResult{}, redaction.ImageOverBudget
	}
	source, err := v.readReference(ctx, ref)
	if err != nil {
		return imageViewResult{}, unavailable
	}
	image, reason := v.normalize(source)
	if reason != "" {
		return imageViewResult{}, unavailable
	}
	if !budget.Take(image.part) {
		return imageViewResult{}, redaction.ImageOverBudget
	}
	v.mu.Lock()
	v.cache(key, cachedImageView{image: image, lifetime: lifetime})
	v.mu.Unlock()
	return image, ""
}
