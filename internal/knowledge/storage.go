package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"clara/internal/blob"
	"clara/internal/db/ent"
	"clara/internal/db/ent/file"
	"clara/internal/db/ent/wikiattachment"
	"clara/internal/db/ent/wikipage"
	"clara/internal/db/entstore"

	"clara/internal/id"
)

const (
	pagesDirectory      = "pages"
	attachmentDirectory = "attachments"
)

type storageTarget struct {
	space      *ent.WikiSpace
	page       *ent.WikiPage
	role       string
	physical   string
	document   string
	attachment string
	asset      *ent.WikiAttachment
	assetDir   bool
	pagesDir   bool
}

func storageParts(name string) ([]string, error) {
	clean, err := blob.Clean(name)
	if err != nil || clean != name {
		return nil, fs.ErrInvalid
	}
	if name == "/" {
		return nil, nil
	}
	return strings.Split(strings.TrimPrefix(name, "/"), "/"), nil
}

func validStorageID(value string) bool {
	return len(value) >= 1 && len(value) <= 80 && value[0] != '-' &&
		!slices.Contains([]string{attachmentDirectory, pagesDirectory}, value) &&
		strings.IndexFunc(value, func(c rune) bool {
			return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_')
		}) < 0
}

func resolveStorage(ctx context.Context, client *ent.Client, actor string, parts []string, write bool) (storageTarget, error) {
	var target storageTarget
	if len(parts) == 0 {
		return target, AuthorizeAccount(ctx, client, actor)
	}
	space, role, err := authorizedSpace(ctx, client, actor, parts[0], write, false)
	if err != nil {
		return target, err
	}
	target.space, target.role, target.physical = space, role, path.Join("/", space.ID)
	children := parts[1:]
	if len(children) > 0 && children[0] == pagesDirectory {
		children = children[1:]
		if len(children) == 0 {
			target.physical = path.Join(target.physical, pagesDirectory)
			target.pagesDir = true
			return target, nil
		}
		if children[0] == spaceDocumentName {
			return target, fs.ErrNotExist
		}
	}
	for i, name := range children {
		last := i+1 == len(children)
		switch name {
		case spaceDocumentName:
			if i != 0 || !last {
				return target, fs.ErrNotExist
			}
			target.document, target.physical = spaceDocumentType, spaceDocumentPath(space.ID)
			return target, nil
		case pageDocumentName:
			if target.page == nil || !last {
				return target, fs.ErrNotExist
			}
			target.document, target.physical = pageDocumentType, pageDocumentPath(space.ID, target.page.ID)
			return target, nil
		case attachmentDirectory:
			if target.page == nil || i+2 < len(children) {
				return target, fs.ErrNotExist
			}
			target.assetDir = last
			target.physical = path.Join(target.physical, attachmentDirectory)
			if !last {
				target.attachment = children[i+1]
				row, err := client.WikiAttachment.Query().Where(wikiattachment.PageIDEQ(target.page.ID),
					wikiattachment.Or(wikiattachment.IDEQ(target.attachment), wikiattachment.NameEQ(target.attachment))).
					Order(ent.Asc(wikiattachment.FieldID)).First(ctx)
				if err != nil && !ent.IsNotFound(err) {
					return target, err
				}
				if row != nil {
					target.asset = row
					target.physical = attachmentPath(space.ID, target.page.ID, row.ID)
				}
			}
			return target, nil
		}
		if target.page != nil {
			return target, fs.ErrNotExist
		}
		page, err := loadPage(ctx, client, space.ID, name, false)
		if err != nil {
			return target, err
		}
		target.page, target.physical = page, pageRootPath(space.ID, page.ID)
	}
	return target, nil
}

func (t storageTarget) directory() bool { return t.document == "" && t.attachment == "" }

func (s *Service) storageRead(ctx context.Context, actor, name string, run func(*ent.Client, storageTarget) error) error {
	parts, err := storageParts(name)
	if err != nil {
		return err
	}
	return s.DB.Read(ctx, func(tx *ent.Tx) error {
		client := tx.Client()
		target, err := resolveStorage(ctx, client, actor, parts, false)
		if err != nil {
			return err
		}
		return run(client, target)
	})
}

func (s *Service) StorageRead(ctx context.Context, actor, name string) ([]byte, string, error) {
	content, err := s.StorageDownloadMetadata(ctx, actor, name)
	if err != nil {
		return nil, "", err
	}
	raw, err := s.readContent(ctx, content)
	return raw, content.Revision, err
}

// StorageDownloadMetadata resolves an immutable file version through wiki access checks.
func (s *Service) StorageDownloadMetadata(ctx context.Context, actor, name string) (blob.DownloadContent, error) {
	var content blob.DownloadContent
	err := s.storageRead(ctx, actor, name, func(client *ent.Client, target storageTarget) error {
		if target.directory() {
			return fs.ErrInvalid
		}
		if target.attachment != "" && target.asset == nil {
			return fs.ErrNotExist
		}
		var err error
		content, err = s.Blobs.KnowledgeContent(ctx, client, target.space.OwnerID, target.physical)
		if err == nil && target.asset != nil {
			if content.Meta == nil {
				content.Meta = make(map[string]any)
			}
			content.Meta["title"] = target.asset.Name
		}
		return err
	})
	return content, err
}

func (s *Service) StorageStat(ctx context.Context, actor, name string) (blob.Entry, error) {
	var entry blob.Entry
	err := s.storageRead(ctx, actor, name, func(client *ent.Client, target storageTarget) error {
		var err error
		entry, err = s.storageEntry(ctx, client, target, name)
		return err
	})
	return entry, err
}

func (s *Service) storageEntry(ctx context.Context, client *ent.Client, target storageTarget, name string) (blob.Entry, error) {
	if target.space == nil {
		return blob.Entry{Path: name, Mode: fs.ModeDir | 0755}, nil
	}
	if target.attachment != "" && target.asset == nil {
		return blob.Entry{}, fs.ErrNotExist
	}
	entry, err := s.Blobs.KnowledgeStat(ctx, client, target.space.OwnerID, target.physical)
	if err != nil {
		return blob.Entry{}, err
	}
	entry.Path = name
	entry.Meta = maps.Clone(entry.Meta)
	if entry.Meta == nil {
		entry.Meta = map[string]any{}
	}
	if target.asset != nil {
		entry.Meta["title"], entry.Meta["media_type"] = target.asset.Name, target.asset.MediaType
	} else if target.assetDir || target.pagesDir {
		return entry, nil
	} else if target.page != nil {
		entry.MetaRevision = target.page.MetadataRevision
		entry.Meta["type"], entry.Meta["title"], entry.Meta["description"], entry.Meta["tags"] =
			pageDocumentType, target.page.Title, target.page.Description, target.page.Tags
		entry.Meta["url"] = wikiPageURL(target.space.ID, target.page.ID)
	} else {
		entry.MetaRevision = target.space.MetadataRevision
		entry.Meta["type"], entry.Meta["title"], entry.Meta["description"] = spaceDocumentType, target.space.Name, target.space.Description
		entry.Meta["url"] = wikiPageURL(target.space.ID, "")
	}
	return entry, nil
}

func wikiPageURL(spaceID, pageID string) string {
	if pageID == "" {
		return path.Join("/spaces", spaceID)
	}
	return path.Join("/spaces", spaceID, "pages", pageID)
}

func (s *Service) StorageList(ctx context.Context, actor, name string) ([]blob.Entry, error) {
	var entries []blob.Entry
	if name == "/" {
		var cursor string
		for {
			result, err := s.ListSpaces(ctx, actor, cursor)
			if err != nil {
				return nil, err
			}
			nodeIDs := make([]int64, 0, len(result.Spaces))
			for _, space := range result.Spaces {
				nodeIDs = append(nodeIDs, space.storageNodeID)
			}
			nodes, err := s.DB.File.Query().Where(file.IDIn(nodeIDs...)).Select(file.FieldID, file.FieldPublicID).All(ctx)
			if err != nil {
				return nil, err
			}
			publicIDs := make(map[int64]string, len(nodes))
			for _, node := range nodes {
				publicIDs[node.ID] = node.PublicID
			}
			for _, space := range result.Spaces {
				entries = append(entries, blob.Entry{ID: publicIDs[space.storageNodeID], Path: path.Join("/", space.ID), Mode: fs.ModeDir | 0755,
					Modified: time.UnixMilli(space.UpdatedAt), Meta: map[string]any{"type": spaceDocumentType, "title": space.Name,
						"description": space.Description, "url": wikiPageURL(space.ID, "")}})
			}
			if len(entries) > blob.MaxTreeEntries {
				return nil, blob.ErrTreeLimit
			}
			if result.NextCursor == "" {
				return entries, nil
			}
			cursor = result.NextCursor
		}
	}
	err := s.storageRead(ctx, actor, name, func(client *ent.Client, target storageTarget) error {
		if !target.directory() {
			return fs.ErrInvalid
		}
		if target.assetDir {
			rows, err := client.WikiAttachment.Query().Where(wikiattachment.PageIDEQ(target.page.ID)).
				Order(ent.Asc(wikiattachment.FieldID)).Limit(blob.MaxTreeEntries + 1).All(ctx)
			if err != nil {
				return err
			}
			ids, err := storageNodeIDs(ctx, client, target.space.OwnerID, rows, func(row *ent.WikiAttachment) string {
				return attachmentPath(target.space.ID, target.page.ID, row.ID)
			})
			if err != nil {
				return err
			}
			for _, row := range rows {
				entries = append(entries, blob.Entry{ID: ids[attachmentPath(target.space.ID, target.page.ID, row.ID)], Path: path.Join(name, row.ID), Mode: 0600, Size: row.Size,
					Modified: time.UnixMilli(row.CreatedAt), Meta: map[string]any{"title": row.Name, "media_type": row.MediaType}})
			}
			return nil
		}
		if !target.pagesDir {
			document := target
			document.document, document.physical = spaceDocumentType, spaceDocumentPath(target.space.ID)
			basename, subdirectory := spaceDocumentName, pagesDirectory
			directory := target
			directory.pagesDir = true
			if target.page != nil {
				document.document, document.physical = pageDocumentType, pageDocumentPath(target.space.ID, target.page.ID)
				basename, subdirectory = pageDocumentName, attachmentDirectory
				directory.pagesDir, directory.assetDir = false, true
			}
			directory.physical = path.Join(target.physical, subdirectory)
			for _, item := range []struct {
				target storageTarget
				name   string
			}{{document, basename}, {directory, subdirectory}} {
				entry, err := s.storageEntry(ctx, client, item.target, path.Join(name, item.name))
				if err != nil {
					return err
				}
				entries = append(entries, entry)
			}
			return nil
		}
		rows, err := client.WikiPage.Query().Where(wikipage.SpaceIDEQ(target.space.ID), wikipage.DeletedAtEQ(0)).
			Select(wikipage.FieldID, wikipage.FieldTitle, wikipage.FieldDescription, wikipage.FieldTags, wikipage.FieldUpdatedAt).
			Order(ent.Asc(wikipage.FieldID)).Limit(blob.MaxTreeEntries + 1).All(ctx)
		if err != nil {
			return err
		}
		ids, err := storageNodeIDs(ctx, client, target.space.OwnerID, rows, func(row *ent.WikiPage) string {
			return pageRootPath(target.space.ID, row.ID)
		})
		if err != nil {
			return err
		}
		for _, row := range rows {
			entries = append(entries, blob.Entry{ID: ids[pageRootPath(target.space.ID, row.ID)], Path: path.Join(name, row.ID), Mode: fs.ModeDir | 0755,
				Modified: time.UnixMilli(row.UpdatedAt), Meta: map[string]any{"type": pageDocumentType, "title": row.Title,
					"description": row.Description, "tags": row.Tags, "url": wikiPageURL(target.space.ID, row.ID)}})
		}
		return nil
	})
	if err == nil && len(entries) > blob.MaxTreeEntries {
		err = blob.ErrTreeLimit
	}
	return entries, err
}

func storageNodeIDs[T any](ctx context.Context, client *ent.Client, owner string, rows []*T, name func(*T) string) (map[string]string, error) {
	ids := make(map[string]string, len(rows))
	for batch := range slices.Chunk(rows, 100) {
		paths := make([][]byte, 0, len(batch))
		for _, row := range batch {
			paths = append(paths, []byte(name(row)))
		}
		files, err := client.File.Query().Where(file.AccountIDEQ(owner), file.KindEQ(string(blob.Knowledge)), file.PathIn(paths...)).
			Select(file.FieldPublicID, file.FieldPath).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, item := range files {
			ids[string(item.Path)] = item.PublicID
		}
	}
	return ids, nil
}

func (s *Service) StoragePath(ctx context.Context, actor, spaceID, pageID string) (string, error) {
	location := path.Join("/", spaceID)
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		client := tx.Client()
		if _, _, err := authorizedSpace(ctx, client, actor, spaceID, false, false); err != nil {
			return err
		}
		if pageID == "" {
			return nil
		}
		if _, err := loadPage(ctx, client, spaceID, pageID, false); err != nil {
			return err
		}
		location = pageRootPath(spaceID, pageID)
		return nil
	})
	return location, err
}

func (s *Service) StorageCreate(ctx context.Context, actor, operationID, folderID, spaceID, title, markdown string) (blob.LibraryEntry, error) {
	if operationID == "" {
		operationID = id.New("wiki_create")
	}
	var input Mutation
	if spaceID == "" {
		input = Mutation{Action: "create_space", LibraryFolderID: folderID, Name: &title}
	} else {
		input = Mutation{Action: "create_page", SpaceID: spaceID, Title: &title, Markdown: markdown}
	}
	receipt, err := s.Mutate(ctx, actor, operationID, input)
	if err != nil {
		return blob.LibraryEntry{}, err
	}
	return receipt.CreatedEntry(), nil
}

func (r MutationResult) CreatedEntry() blob.LibraryEntry {
	return blob.LibraryEntry{
		ID: r.EntryID, Kind: strings.TrimPrefix(r.Action, "create_"), SpaceID: r.SpaceID, PageID: r.PageID,
	}
}

func (s *Service) StorageMkdir(ctx context.Context, actor, name string, parents bool) error {
	parts, err := storageParts(name)
	if err != nil || len(parts) == 0 {
		return fs.ErrInvalid
	}
	owner, err := s.storageOwner(ctx, actor, parts, parents || len(parts) == 1)
	if err != nil {
		return err
	}
	return normalizeError(s.Blobs.WriteKnowledge(ctx, owner, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		_, err := s.makeStorageDirectory(ctx, tx, writer, actor, parts, parents)
		return err
	}))
}

func (s *Service) storageOwner(ctx context.Context, actor string, parts []string, allowCreate bool) (string, error) {
	owner, err := s.ownerOf(ctx, parts[0])
	if allowCreate && errors.Is(err, fs.ErrNotExist) {
		return actor, nil
	}
	return owner, err
}

func (s *Service) makeStorageDirectory(ctx context.Context, tx *ent.Tx, writer *blob.KnowledgeWriter, actor string, parts []string, parents bool) (bool, error) {
	client := tx.Client()
	start := len(parts) - 1
	if parents {
		start = 0
	}
	var created bool
	for i := start; i < len(parts); i++ {
		current := parts[:i+1]
		target, err := resolveStorage(ctx, client, actor, current, false)
		if err == nil {
			if !target.directory() || !parents {
				return false, fs.ErrExist
			}
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		segment := parts[i]
		if !validStorageID(segment) {
			return false, fs.ErrInvalid
		}
		if i == 0 {
			if segment == "search" || segment == "trash" {
				return false, fs.ErrInvalid
			}
			// An inaccessible space and an absent one use the same read error.
			if _, err := tx.WikiSpace.Get(ctx, segment); !ent.IsNotFound(err) {
				if err == nil {
					err = fs.ErrNotExist
				}
				return false, err
			}
			if _, err := s.createSpace(ctx, tx, writer, actor, segment, segment, ""); err != nil {
				return false, err
			}
			created = true
			continue
		}
		parent, err := resolveStorage(ctx, client, actor, parts[:i], true)
		if err != nil {
			return false, err
		}
		if !parent.directory() || parent.page != nil {
			return false, fs.ErrInvalid
		}
		if _, err := s.createPage(ctx, tx, writer, actor, parent.space.ID, CreatePageInput{Title: segment, entryID: segment}); err != nil {
			return false, err
		}
		created = true
	}
	return created, nil
}

func (s *Service) StorageWrite(ctx context.Context, actor, name string, raw []byte, parents, overwrite bool, expected, operationID string) error {
	ctx = entstore.WithoutDebugLogging(ctx)
	parts, err := storageParts(name)
	if err != nil || len(parts) < 2 {
		return fs.ErrInvalid
	}
	if operationID == "" {
		operationID = id.New("file_write")
	}
	owner, err := s.storageOwner(ctx, actor, parts, parents && expected == "")
	if err != nil {
		return err
	}
	return normalizeError(s.Blobs.WriteKnowledge(ctx, owner, func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		client := tx.Client()
		var created bool
		if parents && expected == "" {
			var err error
			created, err = s.makeStorageDirectory(ctx, tx, writer, actor, parts[:len(parts)-1], true)
			if err != nil {
				return err
			}
		}
		target, err := resolveStorage(ctx, client, actor, parts, true)
		if err != nil {
			return err
		}
		if target.directory() {
			return fs.ErrInvalid
		}
		if target.attachment != "" {
			return s.storageWriteAttachment(ctx, tx, writer, target, actor, raw, overwrite, expected, operationID)
		}
		if target.document == spaceDocumentType && target.role != RoleOwner {
			return fs.ErrPermission
		}
		return s.storageWriteDocument(ctx, tx, writer, target, actor, raw, overwrite || created, expected, operationID)
	}))
}

func (s *Service) storageWriteDocument(ctx context.Context, tx *ent.Tx, writer *blob.KnowledgeWriter, target storageTarget, actor string, raw []byte, overwrite bool, expected, operationID string) error {
	if !validOperation(operationID) {
		return fs.ErrInvalid
	}
	request := append([]byte(target.physical+"\x00"+expected+"\x00"), raw...)
	hash := requestHash(request)
	if _, found, err := s.readMutation(ctx, tx.Client(), actor, operationID, "write_document", hash); err != nil || found {
		return err
	}
	if !overwrite {
		return fs.ErrExist
	}
	if err := s.checkStorageDigest(ctx, tx.Client(), target, expected); err != nil {
		return err
	}
	doc, err := parseOKF(raw, target.document)
	if err != nil {
		return err
	}
	title := target.space.Name
	if target.page != nil {
		title = target.page.Title
	}
	labels, err := doc.labels(title)
	if err != nil {
		return err
	}
	old, err := writer.Read(target.physical)
	if err != nil {
		return err
	}
	if bytes.Equal(old, raw) {
		result := MutationResult{Action: "write_document", SpaceID: target.space.ID, MetadataRevision: target.space.MetadataRevision}
		if target.page != nil {
			result.PageID, result.Revision, result.MetadataRevision = target.page.ID, target.page.Revision, target.page.MetadataRevision
		}
		return saveStorageReceipt(ctx, tx, actor, operationID, hash, result, time.Now().UnixMilli())
	}
	if err := writer.Replace(target.physical, raw); err != nil {
		return err
	}
	if err := syncDocumentMeta(writer, target.physical, &doc); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	result := MutationResult{Action: "write_document", SpaceID: target.space.ID}
	if target.page == nil {
		updated, err := tx.WikiSpace.UpdateOneID(target.space.ID).SetName(labels.Title).SetDescription(labels.Description).
			AddMetadataRevision(1).SetUpdatedAt(now).Save(ctx)
		if err != nil {
			return err
		}
		result.MetadataRevision = updated.MetadataRevision
		if err := s.Blobs.RefreshKnowledgeNode(ctx, tx, path.Join("/", target.space.ID)); err != nil {
			return err
		}
	} else {
		page := target.page
		previous, err := parseOKF(old, pageDocumentType)
		if err != nil {
			return err
		}
		update := tx.WikiPage.UpdateOneID(page.ID).SetTitle(labels.Title).SetDescription(labels.Description).SetTags(labels.Tags).SetUpdatedAt(now)
		previousHeader, err := previous.headerBytes()
		if err != nil {
			return err
		}
		nextHeader, err := doc.headerBytes()
		if err != nil {
			return err
		}
		if !bytes.Equal(previousHeader, nextHeader) {
			update.AddMetadataRevision(1)
		}
		if previous.body != doc.body {
			steps, err := ReplaceEditorMarkdown(page.Document, doc.body)
			if err != nil {
				return err
			}
			document, _, err := ApplyEditorSteps(page.Document, steps)
			if err != nil {
				return err
			}
			row, err := recordSteps(ctx, tx, page, actor, operationID, "account-storage", "agent", hash, steps, now)
			if err != nil {
				return err
			}
			update.SetDocument(document).SetRevision(row.Revision)
		}
		updated, err := update.Save(ctx)
		if err != nil {
			return err
		}
		projection := toPage(updated)
		projection.Markdown = doc.body
		if err := s.indexPage(ctx, tx, &projection); err != nil {
			return err
		}
		result.PageID, result.Revision, result.MetadataRevision = page.ID, updated.Revision, updated.MetadataRevision
	}
	return saveStorageReceipt(ctx, tx, actor, operationID, hash, result, now)
}

func saveStorageReceipt(ctx context.Context, tx *ent.Tx, actor, operationID, hash string, result MutationResult, now int64) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return tx.WikiOperation.Create().SetID(operationID).SetAccountID(actor).SetAction(result.Action).
		SetRequestHash(hash).SetResult(raw).SetCreatedAt(now).Exec(ctx)
}

func (s *Service) checkStorageDigest(ctx context.Context, client *ent.Client, target storageTarget, expected string) error {
	if expected == "" {
		return nil
	}
	current, err := s.Blobs.KnowledgeContent(ctx, client, target.space.OwnerID, target.physical)
	if err != nil {
		return err
	}
	if current.Revision != expected {
		return blob.ErrVersionConflict
	}
	return nil
}

func (s *Service) storageWriteAttachment(ctx context.Context, tx *ent.Tx, writer *blob.KnowledgeWriter, target storageTarget, actor string, raw []byte, overwrite bool, expected, operationID string) error {
	if !validOperation(operationID) {
		return fs.ErrInvalid
	}
	result := MutationResult{Action: "write_attachment", SpaceID: target.space.ID, PageID: target.page.ID,
		Revision: target.page.Revision, MetadataRevision: target.page.MetadataRevision}
	request := append([]byte(target.space.ID+"\x00"+target.page.ID+"\x00"+target.attachment+"\x00"+expected+"\x00"), raw...)
	hash := requestHash(request)
	if _, found, err := s.readMutation(ctx, tx.Client(), actor, operationID, result.Action, hash); err != nil || found {
		return err
	}
	if target.asset != nil {
		if !overwrite {
			return fs.ErrExist
		}
		if err := s.checkStorageDigest(ctx, tx.Client(), target, expected); err != nil {
			return err
		}
		if err := writer.Replace(target.physical, raw); err != nil {
			return err
		}
		if err := tx.WikiAttachment.UpdateOneID(target.asset.ID).SetSize(int64(len(raw))).
			SetMediaType(mediaType(http.DetectContentType(raw))).Exec(ctx); err != nil {
			return err
		}
	} else {
		if expected != "" {
			return fs.ErrNotExist
		}
		name, err := cleanField(target.attachment, 255, true)
		if err != nil || name != target.attachment {
			return fs.ErrInvalid
		}
		key := id.New("wiki_attachment")
		if err := writer.Write(attachmentPath(target.space.ID, target.page.ID, key), raw); err != nil {
			return err
		}
		if err := tx.WikiAttachment.Create().SetID(key).SetPageID(target.page.ID).SetName(name).
			SetMediaType(mediaType(http.DetectContentType(raw))).SetSize(int64(len(raw))).SetCreatedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
			return err
		}
		if err := s.Blobs.RefreshKnowledgeNode(ctx, tx, attachmentPath(target.space.ID, target.page.ID, key)); err != nil {
			return err
		}
	}
	return saveStorageReceipt(ctx, tx, actor, operationID, hash, result, time.Now().UnixMilli())
}

func (s *Service) StorageRemove(ctx context.Context, actor, name string, recursive bool) error {
	parts, err := storageParts(name)
	if err != nil || len(parts) == 0 {
		return fs.ErrPermission
	}
	return s.pageWrite(ctx, parts[0], func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		target, err := resolveStorage(ctx, tx.Client(), actor, parts, true)
		if err != nil {
			return err
		}
		switch {
		case target.document != "" || target.assetDir || target.pagesDir:
			return fs.ErrPermission
		case target.attachment != "":
			if target.asset == nil {
				return fs.ErrNotExist
			}
			if err := tx.WikiAttachment.DeleteOneID(target.asset.ID).Exec(ctx); err != nil {
				return err
			}
			return writer.Remove(target.physical)
		case target.page != nil:
			return s.setDeletedPageTx(ctx, tx, actor, target.space.ID, target.page.ID, true)
		default:
			if !recursive {
				exists, err := tx.WikiPage.Query().Where(wikipage.SpaceIDEQ(target.space.ID), wikipage.DeletedAtEQ(0)).Exist(ctx)
				if err != nil {
					return err
				}
				if exists {
					return blob.ErrDirectoryNotEmpty
				}
			}
			return s.setDeletedSpaceTx(ctx, tx, actor, target.space.ID, true)
		}
	})
}

func (s *Service) StorageRename(ctx context.Context, actor, from, to string) error {
	source, fromErr := storageParts(from)
	destination, toErr := storageParts(to)
	if fromErr != nil || toErr != nil || len(source) < 2 || len(destination) < 2 || source[0] != destination[0] || path.Base(from) != path.Base(to) {
		return fs.ErrPermission
	}
	return s.DB.Read(ctx, func(tx *ent.Tx) error {
		target, err := resolveStorage(ctx, tx.Client(), actor, source, true)
		if err != nil || target.page == nil || !target.directory() || target.assetDir || target.pagesDir {
			return errors.Join(err, fs.ErrPermission)
		}
		parent, err := resolveStorage(ctx, tx.Client(), actor, destination[:len(destination)-1], true)
		if err != nil || !parent.directory() || parent.page != nil {
			return errors.Join(err, fs.ErrPermission)
		}
		return nil
	})
}

func (s *Service) StoragePatchMeta(ctx context.Context, actor, name string, patch map[string]any, expected int64) (blob.Entry, error) {
	parts, err := storageParts(name)
	if err != nil || len(parts) == 0 {
		return blob.Entry{}, fs.ErrPermission
	}
	var result blob.Entry
	err = s.pageWrite(ctx, parts[0], func(tx *ent.Tx, writer *blob.KnowledgeWriter) error {
		client := tx.Client()
		target, err := resolveStorage(ctx, client, actor, parts, true)
		if err != nil {
			return err
		}
		if target.page == nil && target.role != RoleOwner {
			return fs.ErrPermission
		}
		if target.attachment != "" && target.asset == nil {
			return fs.ErrNotExist
		}
		if target.assetDir || target.asset != nil || target.pagesDir {
			result, err = writer.PatchMeta(target.physical, patch, expected)
			result.Path = name
			return err
		}
		metaRevision := target.space.MetadataRevision
		documentTarget := target
		documentTarget.document, documentTarget.physical = spaceDocumentType, spaceDocumentPath(target.space.ID)
		if target.page != nil {
			metaRevision = target.page.MetadataRevision
			documentTarget.document, documentTarget.physical = pageDocumentType, pageDocumentPath(target.space.ID, target.page.ID)
		}
		if metaRevision != expected {
			return blob.ErrVersionConflict
		}
		raw, err := writer.Read(documentTarget.physical)
		if err != nil {
			return err
		}
		doc, err := parseOKF(raw, documentTarget.document)
		if err != nil {
			return err
		}
		if _, ok := patch["type"]; ok {
			return fs.ErrPermission
		}
		if _, ok := patch["url"]; ok {
			return fs.ErrPermission
		}
		doc.patch(patch)
		raw, err = doc.bytes()
		if err != nil {
			return err
		}
		if err := s.storageWriteDocument(ctx, tx, writer, documentTarget, actor, raw, true, "", id.New("file_meta")); err != nil {
			return err
		}
		target, err = resolveStorage(ctx, client, actor, parts, false)
		if err == nil {
			result, err = s.storageEntry(ctx, client, target, name)
		}
		return err
	})
	return result, err
}

func (s *Service) StorageSearch(ctx context.Context, actor, name, query, cursor string, limit int) (blob.SearchPage, error) {
	var result blob.SearchPage
	if limit < 1 || limit > 50 {
		return result, fs.ErrInvalid
	}
	var scope []Reference
	var root storageTarget
	if err := s.storageRead(ctx, actor, name, func(_ *ent.Client, target storageTarget) error {
		root = target
		if root.space != nil {
			ref := Reference{SpaceID: root.space.ID}
			if root.document == pageDocumentType {
				ref.PageID = root.page.ID
			}
			scope = []Reference{ref}
		}
		return nil
	}); err != nil {
		return result, err
	}
	if root.assetDir || root.attachment != "" || root.document == spaceDocumentType {
		return result, nil
	}
	key := cursorKey("wiki-storage-search", actor, name, query)
	current, err := decodeCursor(key, cursor)
	if err != nil {
		return result, err
	}
	if root.page != nil {
		parts, _ := storageParts(name)
		if len(parts) > 1 && parts[1] != pagesDirectory {
			name = path.Join("/", parts[0], pagesDirectory, path.Join(parts[1:]...))
		}
	}
	for range 5 {
		hits, err := s.Search(ctx, actor, scope, query, current, limit-len(result.Hits))
		if err != nil {
			return result, err
		}
		for _, hit := range hits.Hits {
			folder, err := s.StoragePath(ctx, actor, hit.Page.SpaceID, hit.Page.ID)
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
				continue
			}
			if err != nil {
				return result, err
			}
			file := path.Join(folder, pageDocumentName)
			if name != "/" && file != name && !strings.HasPrefix(file, name+"/") {
				continue
			}
			entry, err := s.StorageStat(ctx, actor, file)
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
				continue
			}
			if err != nil {
				return result, fmt.Errorf("read wiki search result %q: %w", file, err)
			}
			result.Hits = append(result.Hits, blob.SearchHit{Entry: entry, Snippet: hit.Snippet})
		}
		current = hits.NextCursor
		if current == "" {
			return result, nil
		}
		if len(result.Hits) == limit {
			break
		}
	}
	result.NextCursor = encodeCursor(key, current)
	return result, nil
}

func (s *Service) StorageSearchSpaces(ctx context.Context, actor, name, query, cursor string, limit int) (blob.SearchPage, error) {
	var root storageTarget
	err := s.storageRead(ctx, actor, name, func(_ *ent.Client, target storageTarget) error {
		root = target
		return nil
	})
	if err != nil {
		return blob.SearchPage{}, err
	}
	if root.pagesDir || root.page != nil {
		return blob.SearchPage{}, nil
	}
	var spaceID string
	if root.space != nil {
		spaceID = root.space.ID
	}
	key := cursorKey("wiki-storage-space-search", actor, name, query)
	var position string
	if cursor != "" {
		var ok bool
		position, ok = strings.CutPrefix(cursor, key)
		if !ok || position == "" {
			return blob.SearchPage{}, fs.ErrInvalid
		}
	}
	page, err := s.Blobs.SearchLibrarySpaces(ctx, actor, spaceID, query, position, limit)
	if err != nil {
		return blob.SearchPage{}, err
	}
	var result blob.SearchPage
	for _, hit := range page.Entries {
		entry, err := s.StorageStat(ctx, actor, spaceDocumentPath(hit.SpaceID))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
			continue
		}
		if err != nil {
			return blob.SearchPage{}, err
		}
		result.Hits = append(result.Hits, blob.SearchHit{Entry: entry, EntryKind: "space"})
	}
	if page.NextCursor != "" {
		result.NextCursor = key + page.NextCursor
	}
	return result, nil
}
