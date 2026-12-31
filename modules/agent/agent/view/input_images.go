package view

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"path"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/ent/cloud/turninput"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/imagelimits"
	"clara/internal/selected/chat/cloud/prompting"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/agentfs"
	"clara/pkg/model"
)

type imageInput struct {
	header    chatlog.MessageHeader
	reference string
	files     []chatlog.MessageAttachment
}

func (s *Service) deliveredImageInputs(ctx context.Context, j turnstate.Job) ([]imageInput, error) {
	var inputs []imageInput

	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		rows, err := tx.Message.Query().Where(message.ConversationIDEQ(j.Conversation), message.SendKeyEQ(""),
			message.HasTurnInputsWith(turninput.TurnIDEQ(j.Turn), turninput.DeliveredEQ(true))).
			Select(message.FieldKey, message.FieldRole, message.FieldAttachment, message.FieldChannelID, message.FieldChannelLabel, message.FieldChannelSource, message.FieldCreatedAt).
			Order(message.ByID()).All(ctx)
		if err != nil {
			return err
		}
		files, err := chatlog.MessageBatchFiles(ctx, tx.Client(), j.Conversation, rows...)
		if err != nil {
			return err
		}
		for _, row := range rows {
			attachments := files[row.Key]
			if len(attachments) == 0 {
				continue
			}
			header := chatlog.MessageHeader{ID: row.Key, Event: row.Role, Channel: row.ChannelID, ChannelLabel: row.ChannelLabel, CreatedAt: row.CreatedAt, Source: row.ChannelSource}
			if j.Kind == "ordinary" {
				header = header.ForConversation()
			}
			inputs = append(inputs, imageInput{header: header, reference: chatlog.MessageReference(row), files: attachments})
		}
		return nil
	})
	return inputs, err
}

func currentInputHeaders(messages []model.Message, turn string) map[string]int {
	headers := make(map[string]int)
	for i, message := range messages {
		if message.Role != model.MessageRoleUser || message.Metadata == nil ||
			message.Metadata.TurnID != turn || len(message.Content) == 0 {
			continue
		}
		if header, _, found := chatlog.ModelInputHeader(message); found {
			headers[header.ID] = i
		}
	}
	return headers
}

// attachInputImages materializes only server-recorded attachments into the current model request.
func (s *Service) AttachInputImages(ctx context.Context, j turnstate.Job, limits imagelimits.Limits, request prompting.Request, messages []model.Message, viewed map[string]bool) ([]model.Message, bool, error) {
	inputs, err := s.deliveredImageInputs(ctx, j)
	if err != nil || len(inputs) == 0 {
		return messages, false, err
	}
	headers := currentInputHeaders(messages, j.Turn)
	budget := limits.Budget(request.Tools, messages)
	namespace := s.Workspace.WorkspaceNamespace(j)
	var out, restored []model.Message
	sent := false
	for _, input := range slices.Backward(inputs) {
		var parts []model.MessagePart
		var notes strings.Builder
		for _, file := range input.files {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
			if viewed[chatlog.InputAttachmentURI(file)] {
				continue
			}
			part, reason := s.loadInputImage(ctx, namespace, file, &budget)
			if part.Data != nil {
				parts = append(parts, part)
				sent = true
			} else if reason != "" {
				fmt.Fprintf(&notes, "\nImage attachment %s was omitted. %s", chatlog.InputAttachmentURI(file), reason)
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
			i, found = headers[input.header.ID]
		}
		detail := notes.String()
		if !found {
			detail = chatlog.WithAttachments("Attachments from this message.", input.files, "") + detail
		}
		detail, err = s.Activity.AttachmentDetails(ctx, nil, j.Conversation, "Attachment paths and images omitted from this request", detail)
		if err != nil {
			return nil, false, err
		}
		if found {
			out[i] = appendInputImages(out[i], parts, detail)
			continue
		}
		message := model.NewUserMessage(input.header.ForModel(input.reference).PrependAt(detail, request.Timezone))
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

func (s *Service) loadInputImage(ctx context.Context, namespace agentfs.Namespace, file chatlog.MessageAttachment, budget *imagelimits.InputImageBudget) (model.FilePart, string) {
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
	if !knownImage && blob.FileKind(prefix) != "image" {
		return model.FilePart{}, ""
	}
	if !budget.Supported {
		return model.FilePart{}, "The current model does not accept image inputs."
	}
	if budget.Count <= 0 || budget.WireBytes <= 0 {
		return model.FilePart{}, "The image exceeds the remaining model request budget. Use view with this path if needed."
	}
	maxBytes := s.Blobs.FileLimit("image")
	if content.Size > maxBytes {
		return model.FilePart{}, fmt.Sprintf("The source exceeds the %d-byte image size limit.", maxBytes)
	}
	body, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return model.FilePart{}, unavailable
	}
	image, err := budget.Normalize(body, file.Name, maxBytes, s.Blobs.Limits().ImagePixels)
	if err != nil {
		return model.FilePart{}, "The file could not be decoded as a supported static image. " + err.Error()
	}
	part := model.FilePart{Filename: file.Name, MediaType: image.MIME, Data: image.Data}
	if !budget.Take(part) {
		return model.FilePart{}, "The image exceeds the remaining model request budget. Use view with this path if needed."
	}
	return part, ""
}
