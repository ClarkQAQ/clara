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

	"clara-cloud/ent"
	"clara-cloud/ent/wikiattachment"
	"clara-cloud/ent/wikicomment"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/db/entstore"

	"clara-code/pkg/util/id"
)

type Comment struct {
	ID, ParentID, Author, AuthorID, Body string
	CreatedAt                            int64
	Resolved                             bool
}

type CommentList struct {
	Comments   []Comment
	NextCursor string
}

func (s *Service) ListComments(ctx context.Context, actor, spaceID, pageID, cursor string) (CommentList, error) {
	key := cursorKey("comments", actor, spaceID, pageID)
	after, err := decodeCursor(key, cursor)
	if err != nil {
		return CommentList{}, err
	}
	var result CommentList
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		if _, err := authorizedPage(ctx, tx.Client(), actor, spaceID, pageID, false); err != nil {
			return err
		}
		rows, err := tx.WikiComment.Query().Where(wikicomment.PageIDEQ(pageID), wikicomment.IDGT(after)).
			Order(ent.Asc(wikicomment.FieldID)).Limit(pageSize + 1).All(ctx)
		if err != nil {
			return err
		}
		if len(rows) > pageSize {
			rows = rows[:pageSize]
			result.NextCursor = encodeCursor(key, rows[pageSize-1].ID)
		}
		result.Comments = make([]Comment, 0, len(rows))
		for _, row := range rows {
			result.Comments = append(result.Comments, toComment(row))
		}
		return nil
	})
	return result, err
}

func (s *Service) AddComment(ctx context.Context, actor, spaceID, pageID, parentID, body string) (Comment, error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	body = strings.TrimSpace(body)
	if err := cleanBody(body, 16000); err != nil || body == "" {
		return Comment{}, fs.ErrInvalid
	}
	var result Comment
	err := s.ownerWrite(ctx, spaceID, func(tx *ent.Tx) error {
		if _, err := authorizedPage(ctx, tx.Client(), actor, spaceID, pageID, true); err != nil {
			return err
		}
		if parentID != "" {
			exists, err := tx.WikiComment.Query().Where(wikicomment.IDEQ(parentID), wikicomment.PageIDEQ(pageID)).Exist(ctx)
			if err != nil {
				return err
			}
			if !exists {
				return fs.ErrNotExist
			}
		}
		person, err := tx.Account.Get(ctx, actor)
		if err != nil {
			return err
		}
		row, err := tx.WikiComment.Create().SetID(id.New("wiki_comment")).SetPageID(pageID).SetParentID(parentID).
			SetAuthorID(actor).SetAuthorName(person.DisplayName).SetBody(body).SetCreatedAt(time.Now().UnixMilli()).Save(ctx)
		if err == nil {
			result = toComment(row)
		}
		return err
	})
	return result, err
}

func (s *Service) ResolveComment(ctx context.Context, actor, spaceID, pageID, commentID string, resolved bool) error {
	return s.ownerWrite(ctx, spaceID, func(tx *ent.Tx) error {
		if _, err := authorizedPage(ctx, tx.Client(), actor, spaceID, pageID, true); err != nil {
			return err
		}
		count, err := tx.WikiComment.Update().Where(wikicomment.IDEQ(commentID), wikicomment.PageIDEQ(pageID)).
			SetResolved(resolved).Save(ctx)
		if err == nil && count == 0 {
			return fs.ErrNotExist
		}
		return err
	})
}

func toComment(row *ent.WikiComment) Comment {
	return Comment{ID: row.ID, ParentID: row.ParentID, AuthorID: row.AuthorID, Author: row.AuthorName, Body: row.Body,
		CreatedAt: row.CreatedAt, Resolved: row.Resolved}
}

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
		rows, err := tx.WikiAttachment.Query().Where(wikiattachment.PageIDEQ(pageID)).Order(ent.Asc(wikiattachment.FieldID)).All(ctx)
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
	return s.createAttachment(ctx, actor, spaceID, pageID, name, mediaType(mime.TypeByExtension(path.Ext(name))),
		func(writer *blob.KnowledgeWriter, target string) (int64, error) {
			return writer.ClonePersonal(target, actor, clean)
		})
}

func (s *Service) UploadAttachment(ctx context.Context, actor, spaceID, pageID, name string, body io.Reader) (Attachment, error) {
	if _, err := authorizedPage(ctx, s.DB.Client, actor, spaceID, pageID, true); err != nil {
		return Attachment{}, err
	}
	staged, err := blob.StageContent(ctx, body, s.Blobs.MaxFileBytes())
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
	return s.createAttachment(ctx, actor, spaceID, pageID, name, kind,
		func(writer *blob.KnowledgeWriter, target string) (int64, error) {
			return staged.Size, writer.WriteStaged(target, staged)
		})
}

func (s *Service) createAttachment(ctx context.Context, actor, spaceID, pageID, name, media string,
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
		attachmentID := id.New("wiki_attachment")
		size, err := write(writer, attachmentPath(spaceID, pageID, attachmentID))
		if err != nil {
			return err
		}
		row, err := tx.WikiAttachment.Create().SetID(attachmentID).SetPageID(pageID).SetName(name).
			SetMediaType(media).SetSize(size).SetCreatedAt(time.Now().UnixMilli()).Save(ctx)
		if err == nil {
			result = toAttachment(row)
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
	return path.Join("/", spaceID, pageID, "attachments", attachmentID)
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
