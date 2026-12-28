package agent

import (
	"encoding/base64"
	"fmt"
	"image"
	"slices"
	"strings"

	"clara/pkg/model"
)

// Reserve the text of tool results first. The projection then spends the
// remaining budget on inline pictures and sealed references, newest turn first.
func toolImageCaptions(messages []model.Message) []model.Message {
	var out []model.Message
	for i, message := range messages {
		var parts []model.MessagePart
		for j, part := range message.Content {
			result, ok := model.AsMessagePart[model.ToolResultPart](part)
			if !ok {
				continue
			}
			media, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](result.Output)
			if !ok || !strings.HasPrefix(media.MediaType, "image/") && len(media.AdditionalImages) == 0 {
				continue
			}
			if parts == nil {
				parts = slices.Clone(message.Content)
			}
			if strings.HasPrefix(media.MediaType, "image/") {
				result.Output = model.ToolResultOutputContentText{Text: media.Text}
			} else {
				media.AdditionalImages = nil
				result.Output = media
			}
			parts[j] = result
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

func (v *imageViewSession) projectInline(media model.ToolResultOutputContentMedia, budget *inputImageBudget) (model.ToolResultOutputContent, bool) {
	items := media.Parts()
	selected := items[:0]
	segments := media.TextSegments()
	media.ImageOffsets = nil
	var text strings.Builder
	sent := false
	for i, item := range items {
		text.WriteString(segments[i])
		if strings.HasPrefix(item.MediaType, "image/") {
			picture, reason := v.inlinePicture(item, budget)
			if reason != "" {
				if text.Len() > 0 {
					text.WriteByte('\n')
				}
				fmt.Fprintf(&text, "Tool image %d omitted. %s", i+1, reason)
				if segments[i+1] != "" && !strings.HasPrefix(segments[i+1], "\n") {
					text.WriteByte('\n')
				}
				continue
			}
			item = picture
			sent = true
		}
		media.ImageOffsets = append(media.ImageOffsets, text.Len())
		selected = append(selected, item)
	}
	text.WriteString(segments[len(items)])
	media.Text = text.String()
	if len(selected) == 0 {
		return model.ToolResultOutputContentText{Text: media.Text}, false
	}
	media.Data, media.MediaType = selected[0].Data, selected[0].MediaType
	media.AdditionalImages = nil
	if len(selected) > 1 {
		media.AdditionalImages = selected[1:]
	}
	return media, sent
}

func (v *imageViewSession) inlineFile(item model.ToolImage, budget *inputImageBudget) (model.FilePart, string) {
	next := *budget
	picture, reason := v.inlinePicture(item, &next)
	if reason != "" {
		return model.FilePart{}, reason
	}
	data, err := base64.StdEncoding.DecodeString(picture.Data)
	if err != nil {
		return model.FilePart{}, "The image encoding is invalid."
	}
	*budget = next
	return model.FilePart{Data: data, MediaType: picture.MediaType}, ""
}

func (v *imageViewSession) inlinePicture(item model.ToolImage, budget *inputImageBudget) (model.ToolImage, string) {
	if !budget.supported {
		return model.ToolImage{}, "The current model does not accept image inputs."
	}
	if budget.count <= 0 || budget.wireBytes <= 0 {
		return model.ToolImage{}, imageOverBudget
	}
	// Reuse JPEG and PNG data when it fits the current model's dimensions.
	limits := v.files.Store.Limits()
	config, format, err := image.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(item.Data)))
	if err != nil || (format != "png" && format != "jpeg") || config.Width > budget.ImageEdge || config.Height > budget.ImageEdge ||
		int64(config.Width)*int64(config.Height) > int64(min(budget.ImageOutputPixels, limits.ImagePixels)) {
		raw, err := base64.StdEncoding.DecodeString(item.Data)
		if err != nil {
			return model.ToolImage{}, "The image encoding is invalid."
		}
		view, err := budget.normalize(raw, "", limits.ImageBytes, limits.ImagePixels)
		if err != nil {
			return model.ToolImage{}, err.Error()
		}
		item = model.ToolImage{MediaType: view.MIME, Data: base64.StdEncoding.EncodeToString(view.Data)}
	}
	if !budget.takeSize(encodedImageWireSize(len(item.Data), item.MediaType)) {
		return model.ToolImage{}, imageOverBudget
	}
	return item, ""
}
