package imagelimits

import (
	"encoding/base64"
	"fmt"
	"slices"
	"strings"

	"clara/internal/runtimesettings"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	imagefile "clara/pkg/tool/fs/image"
)

// Reserve space for provider-specific framing, metadata and omitted-image notes.
const inputImageWireMargin = 1 << 20

type Limits struct {
	runtimesettings.ModelLimits
	Window, Output int64
	Supported      bool
	requestBytes   int
}

func ForModel(language model.LanguageModel) Limits {
	var limits Limits
	if m, ok := language.(interface{ ModelRequestBytes() int }); ok {
		limits.requestBytes = m.ModelRequestBytes()
	}
	if m, ok := language.(interface {
		ModelLimits() (int64, int64, []string)
	}); ok {
		window, output, modalities := m.ModelLimits()
		limits.Window, limits.Output = window, output
		limits.Supported = slices.Contains(modalities, "image")
	}
	if m, ok := language.(interface {
		ImageLimits() runtimesettings.ModelLimits
	}); ok {
		limits.ModelLimits = m.ImageLimits()
	}
	limits.ModelLimits = limits.ModelLimits.Effective()
	return limits
}

func (limits Limits) RequestBytes() int {
	if limits.requestBytes > 0 {
		return limits.requestBytes
	}
	return runtimesettings.DefaultLimits().ModelRequestBytes
}

func (limits Limits) imageBudgetBytes() int {
	size := limits.RequestBytes()
	return size - min(inputImageWireMargin, size/32)
}

type InputImageBudget struct {
	Limits
	Count     int
	WireBytes int
}

func (limits Limits) Budget(tools []tool.Tool, messages []model.Message) InputImageBudget {
	if !limits.Supported {
		return InputImageBudget{}
	}
	budget := InputImageBudget{Limits: limits, Count: limits.InputImages}
	definitions := make([]model.ToolInfo, 0, len(tools))
	for _, item := range tools {
		definitions = append(definitions, item.Info())
	}
	estimate, err := prompt.Measure("", messages, definitions)
	if err != nil {
		return budget
	}
	budget.WireBytes = limits.imageBudgetBytes() - estimate.Bytes
	for _, message := range messages {
		for _, part := range message.Content {
			file, ok := model.AsMessagePart[model.FilePart](part)
			if ok && strings.HasPrefix(file.MediaType, "image/") {
				budget.Count--
				budget.WireBytes -= ImageWireSize(file)
			}
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
				if media, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](result.Output); ok {
					for _, item := range media.Parts() {
						if strings.HasPrefix(item.MediaType, "image/") {
							budget.Count--
							budget.WireBytes -= EncodedImageWireSize(len(item.Data), item.MediaType)
						}
					}
				}
			}
		}
	}
	// Measure already includes images projected from tools in previous steps.
	if limits.Window > 0 {
		budget.Count = int(min(int64(budget.Count), (limits.Window-limits.Output-estimate.Tokens)/prompt.ImageTokenEstimate))
	}
	return budget
}

func ImageWireSize(file model.FilePart) int {
	return EncodedImageWireSize(base64.StdEncoding.EncodedLen(len(file.Data)), file.MediaType)
}

func EncodedImageWireSize(size int, mime string) int {
	return size + len(mime) + 128
}

func (b *InputImageBudget) Take(file model.FilePart) bool {
	return b.TakeSize(ImageWireSize(file))
}

func (b *InputImageBudget) TakeSize(size int) bool {
	if !b.Supported || b.Count <= 0 || size > b.WireBytes {
		return false
	}
	b.Count--
	b.WireBytes -= size
	return true
}

func (limits Limits) Normalize(body []byte, filename string, maxBytes int64, maxPixels int) (imagefile.View, error) {
	if int64(len(body)) > maxBytes {
		return imagefile.View{}, fmt.Errorf("the image exceeds %d bytes", maxBytes)
	}
	return imagefile.Normalize(body, filename, limits.options(maxBytes, maxPixels))
}

func (limits Limits) options(maxBytes int64, maxPixels int) imagefile.Options {
	return imagefile.Options{
		MaxBytes: maxBytes, MaxPixels: int64(maxPixels), MaxDimension: limits.ImageEdge,
		MaxOutputPixels: int64(limits.ImageOutputPixels), FirstFrame: true,
		MaxEncodedBytes: int64(limits.imageBudgetBytes() / 4 * 3),
	}
}
