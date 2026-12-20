package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"slices"
	"strings"

	"clara/internal/agentfs"
	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/message"
	"clara/internal/db/ent/turninput"
	"clara/internal/relay"
	"clara/internal/runtimesettings"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	imagefile "clara/pkg/tool/fs/image"
)

// Reserve space for provider-specific framing, metadata and omitted-image notes.
const inputImageWireMargin = 1 << 20

type imageInput struct {
	header    messageHeader
	reference string
	files     []MessageAttachment
}

func (s *Service) deliveredImageInputs(ctx context.Context, j job) ([]imageInput, error) {
	var inputs []imageInput
	root := workspaceRoot(j.project)
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		rows, err := tx.Message.Query().Where(message.ConversationIDEQ(j.conversation), message.SendKeyEQ(""),
			message.HasTurnInputsWith(turninput.TurnIDEQ(j.turn), turninput.DeliveredEQ(true))).
			Select(message.FieldKey, message.FieldReferenceSequence, message.FieldRole, message.FieldAttachment, message.FieldChannelID, message.FieldChannelLabel, message.FieldChannelSource, message.FieldCreatedAt).
			Order(message.ByID()).All(ctx)
		if err != nil {
			return err
		}
		files, err := messageBatchFiles(ctx, tx.Client(), j.conversation, rows...)
		if err != nil {
			return err
		}
		for _, row := range rows {
			attachments := visibleAttachments(files[row.Key], root)
			if len(attachments) == 0 {
				continue
			}
			header := messageHeader{id: row.Key, event: row.Role, channel: row.ChannelID, channelLabel: row.ChannelLabel, createdAt: row.CreatedAt, source: row.ChannelSource}
			if j.kind == "ordinary" {
				header = header.forConversation()
			}
			inputs = append(inputs, imageInput{header: header, reference: messageReference(row), files: attachments})
		}
		return nil
	})
	return inputs, err
}

type imageLimits struct {
	runtimesettings.ModelLimits
	window, output int64
	supported      bool
}

func imageModelLimits(language model.LanguageModel) imageLimits {
	var limits imageLimits
	if m, ok := language.(interface {
		ModelLimits() (int64, int64, []string)
	}); ok {
		window, output, modalities := m.ModelLimits()
		limits.window, limits.output = window, output
		limits.supported = slices.Contains(modalities, "image")
	}
	if m, ok := language.(interface {
		ImageLimits() runtimesettings.ModelLimits
	}); ok {
		limits.ModelLimits = m.ImageLimits()
	}
	limits.ModelLimits = limits.ModelLimits.Effective()
	return limits
}

type inputImageBudget struct {
	imageLimits
	count     int
	wireBytes int
}

func (limits imageLimits) budget(request requestPrompt, messages []model.Message) inputImageBudget {
	if !limits.supported {
		return inputImageBudget{}
	}
	budget := inputImageBudget{imageLimits: limits, count: limits.InputImages}
	definitions := make([]model.ToolInfo, 0, len(request.tools))
	for _, item := range request.tools {
		definitions = append(definitions, item.Info())
	}
	estimate, err := prompt.Measure("", messages, definitions)
	if err != nil {
		return budget
	}
	budget.wireBytes = relay.MaxRequestBodyBytes - inputImageWireMargin - estimate.Bytes
	for _, message := range messages {
		for _, part := range message.Content {
			file, ok := model.AsMessagePart[model.FilePart](part)
			if ok && strings.HasPrefix(file.MediaType, "image/") {
				budget.count--
				budget.wireBytes -= imageWireSize(file)
			}
		}
	}
	// Measure already includes images projected from tools in previous steps.
	if limits.window > 0 {
		budget.count = int(min(int64(budget.count), (limits.window-limits.output-estimate.Tokens)/prompt.ImageTokenEstimate))
	}
	return budget
}

func imageWireSize(file model.FilePart) int {
	return base64.StdEncoding.EncodedLen(len(file.Data)) + len(file.MediaType) + 128
}

func (b *inputImageBudget) take(file model.FilePart) bool {
	size := imageWireSize(file)
	if !b.supported || b.count <= 0 || size > b.wireBytes {
		return false
	}
	b.count--
	b.wireBytes -= size
	return true
}

func currentInputHeaders(messages []model.Message, turn string) map[string]int {
	headers := make(map[string]int)
	for i, message := range messages {
		if message.Role != model.MessageRoleUser || message.Metadata == nil ||
			message.Metadata.TurnID != turn || len(message.Content) == 0 {
			continue
		}
		if header, _, found := modelInputHeader(message); found {
			headers[header.id] = i
		}
	}
	return headers
}

// attachInputImages materializes only server-recorded attachments into the current model request.
func (s *Service) attachInputImages(ctx context.Context, j job, limits imageLimits, request requestPrompt, messages []model.Message, viewed map[string]bool) ([]model.Message, bool, error) {
	inputs, err := s.deliveredImageInputs(ctx, j)
	if err != nil || len(inputs) == 0 {
		return messages, false, err
	}
	headers := currentInputHeaders(messages, j.turn)
	budget := limits.budget(request, messages)
	namespace := s.workspaceNamespace(j)
	var out, restored []model.Message
	sent := false
	for _, input := range slices.Backward(inputs) {
		var parts []model.MessagePart
		var notes strings.Builder
		for _, file := range input.files {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
			if viewed[inputAttachmentURI(file)] {
				continue
			}
			part, reason := s.loadInputImage(ctx, namespace, file, &budget)
			if part.Data != nil {
				parts = append(parts, part)
				sent = true
			} else if reason != "" {
				fmt.Fprintf(&notes, "\nImage attachment %s was omitted. %s", inputAttachmentURI(file), reason)
			}
		}
		if len(parts) == 0 && notes.Len() == 0 {
			continue
		}
		if out == nil {
			out = slices.Clone(messages)
		}
		i, found := headers[input.reference]
		if !found {
			i, found = headers[input.header.id]
		}
		detail := notes.String()
		if !found {
			detail = withAttachments("Attachments from this message.", input.files, "") + detail
		}
		detail, err = s.attachmentDetails(ctx, nil, j.conversation, "Attachment paths and images omitted from this request", detail)
		if err != nil {
			return nil, false, err
		}
		if found {
			out[i] = appendInputImages(out[i], parts, detail)
			continue
		}
		message := model.NewUserMessage(input.header.forModel(input.reference).prependAt(detail, request.timezone))
		restored = append(restored, appendInputImages(message, parts, ""))
	}
	if out == nil {
		return messages, false, nil
	}
	slices.Reverse(restored)
	return append(out, restored...), sent, ctx.Err()
}

func appendInputImages(message model.Message, parts []model.MessagePart, note string) model.Message {
	message.Content = append(slices.Clone(message.Content), parts...)
	if note != "" {
		text, _ := model.AsMessagePart[model.TextPart](message.Content[0])
		text.Text += note
		message.Content[0] = text
	}
	return message
}

func (s *Service) loadInputImage(ctx context.Context, namespace agentfs.Namespace, file MessageAttachment, budget *inputImageBudget) (model.FilePart, string) {
	if file.Directory {
		return model.FilePart{}, ""
	}
	const unavailable = "The file is unavailable."
	knownImage := strings.HasPrefix(file.MIME, "image/") ||
		strings.HasPrefix(mime.TypeByExtension(strings.ToLower(path.Ext(file.Name))), "image/")
	var fallback string
	if knownImage {
		fallback = unavailable
	}
	if !blob.IsConversationFilePath(file.Path) {
		return model.FilePart{}, fallback
	}
	content, err := namespace.ConversationFile(ctx, file.Path)
	if err != nil {
		return model.FilePart{}, fallback
	}
	data, err := s.Blobs.OpenDownload(ctx, content)
	if err != nil {
		return model.FilePart{}, fallback
	}
	defer data.Close()
	reader := bufio.NewReaderSize(data, 512)
	prefix, err := reader.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) {
		return model.FilePart{}, fallback
	}
	sourceType := http.DetectContentType(prefix)
	if !knownImage && blob.FileKind(prefix) != "image" {
		return model.FilePart{}, ""
	}
	if !budget.supported {
		return model.FilePart{}, "The current model does not accept image inputs."
	}
	if budget.count <= 0 || budget.wireBytes <= 0 {
		return model.FilePart{}, "The image exceeds the remaining model request budget. Use image_view with this path if needed."
	}
	maxBytes := s.Blobs.FileLimit("image")
	if content.Size > maxBytes {
		return model.FilePart{}, fmt.Sprintf("The source exceeds the %d-byte image size limit.", maxBytes)
	}
	body, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return model.FilePart{}, unavailable
	}
	image, err := budget.normalize(body, file.Name, sourceType, maxBytes, s.Blobs.Limits().ImagePixels)
	if err != nil {
		return model.FilePart{}, "The file could not be decoded as a supported static image. " + err.Error()
	}
	part := model.FilePart{Filename: file.Name, MediaType: image.MIME, Data: image.Data}
	if !budget.take(part) {
		return model.FilePart{}, "The image exceeds the remaining model request budget. Use image_view with this path if needed."
	}
	return part, ""
}

func (limits imageLimits) normalize(body []byte, filename, sourceType string, maxBytes int64, maxPixels int) (imagefile.View, error) {
	if int64(len(body)) > maxBytes {
		return imagefile.View{}, fmt.Errorf("the image exceeds %d bytes", maxBytes)
	}
	if sourceType == "image/webp" && len(body) >= 21 && string(body[12:16]) == "VP8X" && body[20]&2 != 0 {
		frame, err := firstWebPFrame(body[12:])
		if err != nil {
			return imagefile.View{}, err
		}
		body = frame
	}
	return imagefile.Normalize(body, filename, imagefile.Options{
		MaxBytes: maxBytes, MaxPixels: int64(maxPixels), MaxDimension: limits.ImageEdge,
		MaxOutputPixels: int64(limits.ImageOutputPixels), FirstFrame: true,
		MaxEncodedBytes: (relay.MaxRequestBodyBytes - inputImageWireMargin) * 3 / 4,
	})
}

// An ANMF chunk contains one complete WebP frame following its 16-byte frame header.
func firstWebPFrame(chunks []byte) ([]byte, error) {
	for len(chunks) >= 8 {
		n := int(binary.LittleEndian.Uint32(chunks[4:8]))
		if n < 0 || n > len(chunks)-8 {
			break
		}
		if string(chunks[:4]) == "ANMF" && n >= 24 {
			frame := chunks[24 : 8+n]
			var riff bytes.Buffer
			riff.WriteString("RIFF0000WEBP")
			if string(frame[:4]) == "ALPH" {
				riff.WriteString("VP8X\x0a\x00\x00\x00\x10\x00\x00\x00")
				riff.Write(chunks[14:20])
			}
			riff.Write(frame)
			binary.LittleEndian.PutUint32(riff.Bytes()[4:], uint32(riff.Len()-8))
			return riff.Bytes(), nil
		}
		chunks = chunks[min(len(chunks), 8+n+n%2):]
	}
	return nil, errors.New("invalid animated WebP frame")
}
