package channel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"clara/internal/blob"
	"clara/internal/channel/wire"
	"clara/internal/db/ent/channelbinding"
)

type outboundFile struct {
	Path, Name, Mime string
	SendType         wire.AttachmentType `json:"send_type,omitempty"`
}

func (f outboundFile) needsPreparation() bool {
	return f.SendType != "" && f.SendType != wire.AttachmentFile
}

type preparedDeliveryFile struct {
	file wire.File
	path string
}

func (s *Service) sendOutput(ctx, worker context.Context, binding Binding, adapter wire.Sender, deliveryID string, options wire.SendOptions, body string, raw json.RawMessage, progress int) error {
	var files []outboundFile
	if err := json.Unmarshal(raw, &files); err != nil {
		return err
	}
	first := min(max(0, progress-1), len(files))
	fileSender, canSendFiles := adapter.(wire.FileSender)
	types := wire.AttachmentTypes(binding.Platform)
	for _, item := range files[first:] {
		if item.SendType != "" && (!canSendFiles || !slices.Contains(types, item.SendType)) {
			return wire.ErrAttachmentUnavailable
		}
	}
	if !canSendFiles {
		for _, item := range files {
			body += "\nAttachment: " + item.Name
		}
		files = nil
	}
	var prepared map[int]preparedDeliveryFile
	if canSendFiles && slices.ContainsFunc(files[first:], outboundFile.needsPreparation) {
		preparer, ok := adapter.(wire.FilePreparer)
		if !ok {
			return wire.ErrAttachmentUnavailable
		}
		directory, err := os.MkdirTemp("", "clara-delivery-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(directory)
		prepared, err = s.prepareDeliveryFiles(ctx, binding.Account, preparer, files, first, directory)
		if err != nil {
			return err
		}
	}
	mark := func(position int) error {
		persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		return s.markDeliveryProgress(persist, deliveryID, position)
	}
	if progress == 0 {
		if body != "" {
			if err := adapter.Send(ctx, options, body); err != nil {
				return err
			}
		}
		if err := mark(1); err != nil {
			return err
		}
	}
	fileCtx := ctx
	telegram := binding.Platform == string(channelbinding.PlatformTelegram)
	if telegram {
		// The Telegram adapter sets its own upload and send deadlines for each attachment.
		fileCtx = worker
	}
	for index := first; index < len(files); index++ {
		if body != "" || index > 0 {
			options.ReplyKey, options.QuoteMessageID = "", ""
		}
		var file wire.File
		var err error
		if item, ok := prepared[index]; ok {
			file = item.file
			file.Body, err = os.ReadFile(item.path)
		} else if telegram {
			read, cancel := context.WithTimeout(fileCtx, channelDeliveryTimeout)
			file, err = s.readOutboundFile(read, binding.Account, files[index])
			cancel()
		} else {
			file, err = s.readOutboundFile(ctx, binding.Account, files[index])
		}
		if err != nil {
			return err
		}
		if err := fileSender.SendFile(fileCtx, options, file); err != nil {
			return err
		}
		if err := mark(index + 2); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) prepareDeliveryFiles(ctx context.Context, account string, preparer wire.FilePreparer, files []outboundFile, first int, directory string) (map[int]preparedDeliveryFile, error) {
	prepared := make(map[int]preparedDeliveryFile)
	for index := first; index < len(files); index++ {
		item := files[index]
		if !item.needsPreparation() {
			continue
		}
		file, err := s.readOutboundFile(ctx, account, item)
		if err != nil {
			return nil, err
		}
		file, err = preparer.PrepareFile(ctx, file)
		if err != nil {
			return nil, err
		}
		if int64(len(file.Body)) > s.blobs.MaxFileBytes() {
			return nil, fmt.Errorf("%w: prepared media exceeds the file size limit", wire.ErrAttachmentUnavailable)
		}
		// Spill each payload so preparing a batch holds only one attachment in memory.
		name := filepath.Join(directory, strconv.Itoa(index))
		if err := os.WriteFile(name, file.Body, 0600); err != nil {
			return nil, err
		}
		file.Body = nil
		prepared[index] = preparedDeliveryFile{file: file, path: name}
	}
	return prepared, nil
}

func (s *Service) readOutboundFile(ctx context.Context, account string, item outboundFile) (wire.File, error) {
	var body []byte
	var err error
	if blob.ChatFileID(item.Path) != "" {
		var content blob.DownloadContent
		content, err = s.blobs.ChatFileContent(ctx, account, item.Path)
		if err == nil {
			body, err = s.blobs.ReadDownload(ctx, content)
		}
	} else {
		body, err = s.blobs.Read(ctx, account, item.Path)
	}
	if err != nil {
		if item.SendType != "" && errors.Is(err, fs.ErrNotExist) {
			return wire.File{}, fmt.Errorf("%w: saved attachment is missing", wire.ErrAttachmentUnavailable)
		}
		return wire.File{}, err
	}
	if item.Mime == "" {
		item.Mime = http.DetectContentType(body)
	}
	return wire.File{Name: item.Name, Mime: item.Mime, Body: body, Type: item.SendType}, nil
}
