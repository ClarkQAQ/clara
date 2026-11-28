package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image/gif"
	"image/png"
	"io"
	"mime"
	"net/http"
	"path"
	"slices"
	"strings"

	"clara-cloud/ent"
	"clara-cloud/ent/message"
	"clara-cloud/ent/turninput"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/relay"
	"clara-code/pkg/core/prompt"
	"clara-code/pkg/model"
	imagefile "clara-code/pkg/tool/fs/image"
)

const (
	inputImageMaxCount   = 10
	inputImageMaxPixels  = 16_000_000
	inputImageViewPixels = 2_000_000
	inputImageWireMargin = 1 << 20
	inputImageTokens     = 8192
)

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

type inputImageBudget struct {
	supported bool
	count     int
	wireBytes int
}

func imageModelLimits(language model.LanguageModel) (window, output int64, supported bool) {
	limits, ok := language.(interface {
		ModelLimits() (int64, int64, []string)
	})
	if !ok {
		return 0, 0, false
	}
	window, output, modalities := limits.ModelLimits()
	return window, output, slices.Contains(modalities, "image")
}

func budgetInputImages(language model.LanguageModel, request requestPrompt, messages []model.Message) inputImageBudget {
	window, output, supported := imageModelLimits(language)
	if !supported {
		return inputImageBudget{}
	}
	budget := inputImageBudget{supported: true, count: inputImageMaxCount}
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
	if window > output {
		budget.count = int(min(int64(budget.count), (window-output-estimate.Tokens)/inputImageTokens))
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
func (s *Service) attachInputImages(ctx context.Context, j job, language model.LanguageModel, request requestPrompt, messages []model.Message) ([]model.Message, bool, error) {
	inputs, err := s.deliveredImageInputs(ctx, j)
	if err != nil || len(inputs) == 0 {
		return messages, false, err
	}
	headers := currentInputHeaders(messages, j.turn)
	budget := budgetInputImages(language, request, messages)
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
		if found {
			out[i] = appendInputImages(out[i], parts, notes.String())
			continue
		}
		body := "Attachments from this message."
		for _, file := range input.files {
			body += "\nAttachment: " + inputAttachmentURI(file)
		}
		message := model.NewUserMessage(input.header.forModel(input.reference).prepend(body))
		restored = append(restored, appendInputImages(message, parts, notes.String()))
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
	if !knownImage && !strings.HasPrefix(sourceType, "image/") {
		return model.FilePart{}, ""
	}
	if !budget.supported {
		return model.FilePart{}, "The current model does not accept image inputs."
	}
	if budget.count <= 0 || budget.wireBytes <= 0 {
		return model.FilePart{}, "The image exceeds the remaining model request budget."
	}
	if content.Size > imagefile.DefaultMaxBytes {
		return model.FilePart{}, "The source exceeds the image size limit."
	}
	body, err := io.ReadAll(io.LimitReader(reader, imagefile.DefaultMaxBytes+1))
	if err != nil {
		return model.FilePart{}, unavailable
	}
	image, err := normalizeInputImage(body, file.Name, sourceType)
	if err != nil {
		return model.FilePart{}, "The file could not be decoded as a supported static image."
	}
	part := model.FilePart{Filename: file.Name, MediaType: image.MIME, Data: image.Data}
	if !budget.take(part) {
		return model.FilePart{}, "The image exceeds the remaining model request budget."
	}
	return part, ""
}

func normalizeInputImage(body []byte, filename, sourceType string) (imagefile.View, error) {
	options := imagefile.Options{MaxPixels: inputImageMaxPixels, MaxOutputPixels: inputImageViewPixels}
	if sourceType != "image/gif" {
		return imagefile.Normalize(body, filename, options)
	}

	// Decode only the first frame instead of retaining an unbounded number of GIF frames.
	config, err := gif.DecodeConfig(bytes.NewReader(body))
	if err != nil || config.Width <= 0 || config.Height <= 0 || config.Width > inputImageMaxPixels/config.Height {
		return imagefile.View{}, errors.New("invalid GIF dimensions")
	}
	frame, err := gif.Decode(bytes.NewReader(body))
	if err != nil {
		return imagefile.View{}, err
	}
	var still bytes.Buffer
	if err := png.Encode(&still, frame); err != nil {
		return imagefile.View{}, err
	}
	return imagefile.Normalize(still.Bytes(), "frame.png", options)
}
