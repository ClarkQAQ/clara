package knowledge

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/wikiattachment"
	"clara/internal/db/entstore"
	"clara/internal/id"
)

type Attachment struct {
	ID, Name, ContentType string
	Size, CreatedAt       int64
}

func (s *Service) ListAttachments(ctx context.Context, actor, spaceID, pageID string) ([]Attachment, error) {
	var result []Attachment
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		if _, err := authorizedPage(ctx, tx.Client(), actor, spaceID, pageID, false); err != nil {
			return err
		}
		rows, err := tx.WikiAttachment.Query().Where(wikiattachment.PageIDEQ(pageID)).
			Order(ent.Asc(wikiattachment.FieldCreatedAt, wikiattachment.FieldID)).All(ctx)
		if err != nil {
			return err
		}
		result = make([]Attachment, 0, len(rows))
		for _, row := range rows {
			result = append(result, toAttachment(row))
		}
		return nil
	})
	return result, err
}

func (s *Service) CopyAttachment(ctx context.Context, actor, spaceID, pageID, sourcePath string) (Attachment, error) {
	clean, err := blob.Clean(sourcePath)
	if err != nil || clean == "/" {
		return Attachment{}, fs.ErrInvalid
	}
	name := path.Base(clean)
	return s.createAttachment(ctx, actor, spaceID, pageID, name, mediaType(mime.TypeByExtension(path.Ext(name))), "",
		func(writer *blob.KnowledgeWriter, target string) (int64, error) {
			return writer.ClonePersonal(target, actor, clean)
		})
}

func (s *Service) UploadAttachment(ctx context.Context, actor, spaceID, pageID, name, uploadKey string, body io.Reader) (Attachment, error) {
	if _, err := authorizedPage(ctx, s.DB.Client, actor, spaceID, pageID, true); err != nil {
		return Attachment{}, err
	}
	var attachmentID string
	if uploadKey != "" {
		key, err := cleanField(uploadKey, 128, true)
		if err != nil {
			return Attachment{}, err
		}
		attachmentID = id.Derive("wiki_attachment", "upload", strings.Join([]string{actor, spaceID, pageID, key}, "\x00"))
	}
	staged, err := blob.StageContent(ctx, body, s.Blobs.MaxUploadBytes())
	if err != nil {
		return Attachment{}, err
	}
	defer staged.Close()
	reader, err := staged.Open()
	if err != nil {
		return Attachment{}, err
	}
	var sample [512]byte
	n, err := io.ReadFull(reader, sample[:])
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		err = nil
	}
	if err := errors.Join(err, reader.Close()); err != nil {
		return Attachment{}, err
	}
	kind := mediaType(http.DetectContentType(sample[:n]))
	return s.createAttachment(ctx, actor, spaceID, pageID, name, kind, attachmentID,
		func(writer *blob.KnowledgeWriter, target string) (int64, error) {
			return staged.Size, writer.WriteStaged(target, staged)
		})
}

func (s *Service) createAttachment(ctx context.Context, actor, spaceID, pageID, name, media, uploadID string,
	write func(*blob.KnowledgeWriter, string) (int64, error)) (Attachment, error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	name, err := cleanField(name, 255, true)
	if err != nil || strings.ContainsAny(name, "/\\") || name == "." || name == ".." {
		return Attachment{}, fs.ErrInvalid
	}
	var result Attachment
	err = s.pageWrite(ctx, spaceID, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		if _, err := authorizedPage(ctx, tx.Client(), actor, spaceID, pageID, true); err != nil {
			return err
		}
		attachmentID := uploadID
		if attachmentID == "" {
			attachmentID = id.New("wiki_attachment")
		} else {
			row, err := tx.WikiAttachment.Query().Where(wikiattachment.IDEQ(attachmentID), wikiattachment.PageIDEQ(pageID)).Only(ctx)
			if err == nil {
				result = toAttachment(row)
				return nil
			}
			if !ent.IsNotFound(err) {
				return err
			}
		}
		size, err := write(writer, attachmentPath(spaceID, pageID, attachmentID))
		if err != nil {
			return err
		}
		row, err := tx.WikiAttachment.Create().SetID(attachmentID).SetPageID(pageID).SetName(name).
			SetMediaType(media).SetSize(size).SetCreatedAt(time.Now().UnixMilli()).Save(ctx)
		if err == nil {
			result = toAttachment(row)
			return s.Blobs.RefreshKnowledgeNode(ctx, tx, attachmentPath(spaceID, pageID, attachmentID))
		}
		return err
	})
	return result, err
}

func (s *Service) GetAttachment(ctx context.Context, actor, spaceID, pageID, attachmentID string) (Attachment, blob.DownloadContent, error) {
	var result Attachment
	var content blob.DownloadContent
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		space, _, err := authorizedSpace(ctx, tx.Client(), actor, spaceID, false, false)
		if err != nil {
			return err
		}
		if _, err := loadPage(ctx, tx.Client(), spaceID, pageID, false); err != nil {
			return err
		}
		row, err := tx.WikiAttachment.Query().Where(wikiattachment.IDEQ(attachmentID), wikiattachment.PageIDEQ(pageID)).Only(ctx)
		if err != nil {
			return normalizeError(err)
		}
		content, err = s.Blobs.KnowledgeContent(ctx, tx.Client(), space.OwnerID, attachmentPath(spaceID, pageID, attachmentID))
		if err == nil {
			result = toAttachment(row)
		}
		return err
	})
	return result, content, err
}

func toAttachment(row *ent.WikiAttachment) Attachment {
	return Attachment{ID: row.ID, Name: row.Name, ContentType: row.MediaType, Size: row.Size, CreatedAt: row.CreatedAt}
}

func attachmentPath(spaceID, pageID, attachmentID string) string {
	return path.Join(pageRootPath(spaceID, pageID), attachmentDirectory, attachmentID)
}

func mediaType(raw string) string {
	kind, _, _ := mime.ParseMediaType(raw)
	switch kind {
	case "audio/wave", "audio/x-wav":
		return "audio/wav"
	case "application/ogg":
		return "audio/ogg"
	case "image/jpeg", "image/png", "image/gif", "image/webp", "video/mp4", "video/webm",
		"audio/mpeg", "audio/wav", "audio/ogg", "application/pdf":
		return kind
	default:
		return "application/octet-stream"
	}
}
