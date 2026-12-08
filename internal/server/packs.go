package server

import (
	"context"
	"io/fs"
	"net/http"
	"path"
	"strconv"

	"clara/internal/agentfs"
	"clara/internal/blob"
	"github.com/labstack/echo/v5"
)

type libraryPack struct {
	EntryID   string     `json:"entryId"`
	Name      string     `json:"name"`
	OwnerName string     `json:"ownerName"`
	Role      string     `json:"role"`
	Kind      blob.Scope `json:"kind"`
}

func packView(pack blob.Pack) libraryPack {
	return libraryPack{EntryID: pack.ID, Name: pack.Name, OwnerName: pack.Owner, Role: pack.Role, Kind: pack.Kind}
}

func (s *Server) packRoutes(api *echo.Group) {
	api.Match([]string{http.MethodGet, http.MethodPost}, "/library/packs", echo.WrapHandler(s.libraryAuth(s.packs)))
	api.Match([]string{http.MethodGet, http.MethodPatch, http.MethodDelete}, "/library/packs/:id", echo.WrapHandler(s.libraryAuth(s.pack)))
	api.Match([]string{http.MethodGet, http.MethodPost, http.MethodDelete}, "/library/packs/:id/items", echo.WrapHandler(s.libraryAuth(s.packItems)))
	api.Match([]string{http.MethodGet, http.MethodHead, http.MethodPut}, "/library/packs/:id/file", echo.WrapHandler(s.libraryAuth(s.packStickerFile)))
	api.Match([]string{http.MethodGet, http.MethodHead, http.MethodPost}, "/library/packs/:id/zip", echo.WrapHandler(s.libraryAuth(s.packZip)))
	api.POST("/library/packs/:id/transfer", echo.WrapHandler(s.libraryAuth(s.transferPackItems)))
	registerGet(api, "/library/packs/:id/history", s.libraryAuth(s.packHistory))
}

func (s *Server) packs(w http.ResponseWriter, r *http.Request, actor string) {
	ctx := r.Context()
	if r.Method == http.MethodGet {
		packs, err := s.Blobs.ListPacks(ctx, actor, blob.Scope(r.URL.Query().Get("kind")))
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		result := make([]libraryPack, 0, len(packs))
		for _, pack := range packs {
			result = append(result, packView(pack))
		}
		libraryJSON(w, http.StatusOK, map[string]any{"packs": result})
		return
	}
	var input struct {
		Name string     `json:"name"`
		Kind blob.Scope `json:"kind"`
	}
	if err := decodeTransferUploadJSON(w, r, &input, false); err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	pack, err := s.Blobs.CreatePack(ctx, actor, input.Kind, input.Name)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	libraryJSON(w, http.StatusCreated, packView(pack))
}

func (s *Server) pack(w http.ResponseWriter, r *http.Request, actor string) {
	ctx, id := r.Context(), r.PathValue("id")
	var err error
	switch r.Method {
	case http.MethodGet:
		pack, err := s.Blobs.GetPack(ctx, actor, id)
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		libraryJSON(w, http.StatusOK, packView(pack))
		return
	case http.MethodPatch:
		var input struct {
			Name string `json:"name"`
		}
		if err := decodeTransferUploadJSON(w, r, &input, false); err != nil {
			s.transferUploadError(w, r, err)
			return
		}
		err = s.Blobs.RenamePack(ctx, actor, id, input.Name)
	case http.MethodDelete:
		err = s.Blobs.DeletePack(ctx, actor, id)
	}
	if err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) packItems(w http.ResponseWriter, r *http.Request, actor string) {
	ctx, id := r.Context(), r.PathValue("id")
	args := r.URL.Query()
	name := args.Get("path")
	var err error
	switch r.Method {
	case http.MethodGet:
		if name == "" {
			name = "/"
		}
		value, err := s.Blobs.GetPack(ctx, actor, id)
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		entries, err := s.Blobs.PackList(ctx, actor, id, name)
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		if value.Kind == blob.StickerPacks {
			libraryJSON(w, http.StatusOK, map[string]any{"files": stickerSummaries(entries)})
			return
		}
		if name != "/" {
			s.libraryError(w, r, fs.ErrInvalid)
			return
		}
		root := path.Join(agentfs.SkillPacksRoot, value.Name)
		if value.Role != "owner" {
			root = path.Join(agentfs.SharedRoot, value.ID)
		}
		skills := make([]managedSkill, 0, len(entries))
		for _, entry := range entries {
			skill, err := summarizeSkill(entry, root, func(name string) (blob.Entry, error) {
				return s.Blobs.PackStat(ctx, actor, id, name)
			}, func(name string) ([]byte, error) {
				body, _, err := s.Blobs.PackReadVersion(ctx, actor, id, name)
				return body, err
			})
			if err != nil {
				s.libraryError(w, r, err)
				return
			}
			skill.EntryID = ""
			skills = append(skills, skill)
		}
		libraryJSON(w, http.StatusOK, map[string]any{"skills": skills})
		return
	case http.MethodPost:
		if to := args.Get("to"); to != "" {
			err = s.Blobs.PackRename(ctx, actor, id, name, to, false)
		} else {
			err = s.Blobs.PackMkdir(ctx, actor, id, name)
		}
	case http.MethodDelete:
		err = s.Blobs.PackRemove(ctx, actor, id, name, args.Get("recursive") == "1")
	}
	if err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) transferPackItems(w http.ResponseWriter, r *http.Request, actor string) {
	var input struct {
		Paths []string `json:"paths"`
		Move  bool     `json:"move"`
	}
	if err := decodeTransferUploadJSON(w, r, &input, false); err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	if err := s.Blobs.TransferPackItems(r.Context(), actor, r.PathValue("id"), input.Paths, input.Move); err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) packHistory(w http.ResponseWriter, r *http.Request, actor string) {
	var before int64
	if key := r.URL.Query().Get("before"); key != "" {
		value, err := strconv.ParseInt(key, 10, 64)
		if err != nil || value <= 0 {
			s.libraryError(w, r, fs.ErrInvalid)
			return
		}
		before = value
	}
	const pageSize = 50
	changes, err := s.Blobs.PackHistory(r.Context(), actor, r.PathValue("id"), before, pageSize+1)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	next := ""
	if len(changes) > pageSize {
		changes = changes[:pageSize]
		next = strconv.FormatInt(changes[pageSize-1].ID, 10)
	}
	type historyRow struct {
		ID            string   `json:"id"`
		ActorName     string   `json:"actorName"`
		Operation     string   `json:"operation"`
		Paths         []string `json:"paths"`
		PreviousPaths []string `json:"previousPaths"`
		CreatedAt     int64    `json:"createdAt"`
	}
	result := make([]historyRow, 0, len(changes))
	for _, change := range changes {
		result = append(result, historyRow{
			ID: strconv.FormatInt(change.ID, 10), ActorName: change.Actor, Operation: change.Operation,
			Paths: append([]string{}, change.Paths...), PreviousPaths: append([]string{}, change.PreviousPaths...), CreatedAt: change.CreatedAt,
		})
	}
	libraryJSON(w, http.StatusOK, map[string]any{"changes": result, "nextCursor": next})
}

func (s *Server) packStickerFile(w http.ResponseWriter, r *http.Request, actor string) {
	args := r.URL.Query()
	intent := transferUploadIntent{Target: transferTarget{Kind: "pack_sticker", EntryID: r.PathValue("id"), Path: args.Get("path")}}
	if r.Method == http.MethodPut {
		intent.Overwrite = args.Get("overwrite") == "1"
		intent.Revision = r.Header.Get("If-Match")
		s.relayPackUpload(w, r, actor, intent, s.Blobs.MaxFileBytes())
		return
	}
	content, err := s.resolveDownloadContent(r.Context(), actor, intent.Target)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	kind, disposition := "application/octet-stream", attachmentDisposition("", path.Base(content.Path))
	if args.Get("preview") == "1" {
		reader, err := s.Blobs.OpenDownload(r.Context(), content)
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		kind = blob.StickerContentType(reader)
		_ = reader.Close()
		if kind == "" {
			s.transferUploadError(w, r, blob.ErrInvalidSticker)
			return
		}
		disposition = ""
	}
	s.serveTransferContent(w, r, content, kind, disposition)
}

func (s *Server) relayPackUpload(w http.ResponseWriter, r *http.Request, actor string, intent transferUploadIntent, limit int64) {
	ctx := r.Context()
	if _, err := s.resolvePackUpload(ctx, actor, intent.Target); err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	staged, err := blob.StageContent(ctx, http.MaxBytesReader(w, r.Body, limit), limit)
	if err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	defer staged.Close()
	revision, err := s.applyPackUpload(ctx, actor, intent, staged)
	if err != nil {
		s.transferUploadError(w, r, err)
		return
	}
	writeTransferUploadComplete(w, revision)
}

func (s *Server) resolvePackUpload(ctx context.Context, actor string, target transferTarget) (resolvedTransfer, error) {
	pack, err := s.Blobs.GetPack(ctx, actor, target.EntryID)
	if err != nil {
		return resolvedTransfer{}, err
	}
	if pack.Role != "owner" && pack.Role != blob.ShareEditor {
		return resolvedTransfer{}, fs.ErrPermission
	}
	if target.Kind == "pack_zip" && len(target.IDs) == 0 && target.Path == "" {
		return resolvedTransfer{limit: blob.MaxTreeBytes}, nil
	}
	if target.Kind != "pack_sticker" || pack.Kind != blob.StickerPacks {
		return resolvedTransfer{}, fs.ErrInvalid
	}
	name, err := blob.Clean(target.Path)
	if err != nil || name == "/" || name != target.Path {
		return resolvedTransfer{}, fs.ErrInvalid
	}
	return resolvedTransfer{name: name, limit: s.Blobs.MaxFileBytes()}, nil
}

func (s *Server) applyPackUpload(ctx context.Context, actor string, intent transferUploadIntent, staged *blob.StagedContent) (string, error) {
	target := intent.Target
	if target.Kind == "pack_sticker" {
		revision, err := intent.expectedRevision()
		if err != nil {
			return "", err
		}
		return s.Blobs.PackWriteStaged(ctx, actor, target.EntryID, target.Path, staged, intent.Overwrite, revision)
	}
	pack, err := s.Blobs.GetPack(ctx, actor, target.EntryID)
	if err != nil {
		return "", err
	}
	if pack.Kind == blob.SkillPacks {
		return "", s.importPackSkills(ctx, actor, pack.ID, target.Name, intent.Revision, staged)
	}
	return "", s.importPackStickers(ctx, actor, pack.ID, target.Name, intent.Revision, staged)
}
