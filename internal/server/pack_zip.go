package server

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"slices"
	"strings"
	"time"

	"clara/internal/blob"
)

func (s *Server) packZip(w http.ResponseWriter, r *http.Request, actor string) {
	args := r.URL.Query()
	target := transferTarget{Kind: "pack_zip", EntryID: r.PathValue("id"), Name: args.Get("name"), IDs: args["id"]}
	if r.Method == http.MethodPost {
		s.relayPackUpload(w, r, actor, transferUploadIntent{Target: target, Revision: args.Get("revision")}, blob.MaxTreeBytes)
		return
	}
	s.servePackZip(w, r, actor, target, "")
}

func packZipRoots(pack blob.Pack, ids []string) ([]string, string, error) {
	if len(ids) == 0 {
		return []string{"/"}, pack.Name + ".zip", nil
	}
	if pack.Kind != blob.SkillPacks {
		return nil, "", fs.ErrInvalid
	}
	roots, name, err := skillExportRoots(ids)
	if len(roots) > 1 {
		name = pack.Name + ".zip"
	}
	return roots, name, err
}

func (s *Server) packZipRevision(ctx context.Context, actor string, target transferTarget) (string, error) {
	pack, err := s.Blobs.GetPack(ctx, actor, target.EntryID)
	if err != nil {
		return "", err
	}
	roots, _, err := packZipRoots(pack, target.IDs)
	if err != nil {
		return "", err
	}
	versions, err := s.Blobs.PackTreeVersions(ctx, actor, pack.ID, roots)
	if err != nil {
		return "", err
	}
	for _, root := range roots {
		if versions[root] == "" {
			return "", fs.ErrNotExist
		}
	}
	return blob.TreeContentRevision(versions), nil
}

func (s *Server) servePackZip(w http.ResponseWriter, r *http.Request, actor string, target transferTarget, expected string) {
	ctx := r.Context()
	pack, err := s.Blobs.GetPack(ctx, actor, target.EntryID)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	roots, name, err := packZipRoots(pack, target.IDs)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	file, _, err := s.buildLibraryArchive(ctx, func(visit func(string, blob.Entry, io.Reader) error) error {
		return s.Blobs.VisitPackTreeContentVersion(ctx, actor, pack.ID, roots, expected, visit)
	})
	if errors.Is(err, blob.ErrVersionConflict) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	defer removeSkillExport(file)
	if expected != "" {
		w.Header().Set("ETag", `"`+expected+`"`)
	}
	serveTransferReader(w, r, name, time.Time{}, file, "application/zip", attachmentDisposition(target.Name, name))
}

func (s *Server) importPackSkills(ctx context.Context, actor, id, filename, requested string, archive *blob.StagedContent) error {
	parsed, err := parseSkills(ctx, archive, filename, s.Blobs.MaxFileBytes(), true)
	if err != nil {
		return err
	}
	defer parsed.close()
	updates := parsed.updates
	roots := make([]string, 0, len(updates))
	for _, item := range updates {
		roots = append(roots, item.Root)
	}
	state := func() (skillConflicts, error) {
		versions, err := s.Blobs.PackTreeVersions(ctx, actor, id, roots)
		for i := range updates {
			updates[i].Expected = versions[updates[i].Root]
		}
		return conflictRevision(actor+"\x00"+id, filename, archive.SHA256, updates, versions), err
	}
	return applyPackImport(requested, state, func() error {
		return s.Blobs.ReplacePackTrees(ctx, actor, id, updates)
	})
}

func (s *Server) importPackStickers(ctx context.Context, actor, id, filename, requested string, archive *blob.StagedContent) error {
	file, err := archive.Open()
	if err != nil {
		return err
	}
	defer file.Close()
	entries, err := libraryZipEntries(file, archive.Size, s.Blobs.MaxFileBytes(), true)
	if err != nil {
		return err
	}
	var staged skillUpload
	defer staged.close()
	files := make([]blob.TreeFile, 0, len(entries))
	var paths []string
	for name, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		item := blob.TreeFile{Path: "/" + name, Mode: entry.Mode().Type() | entry.Mode().Perm()}
		if !item.Mode.IsDir() {
			source, err := stageLibraryZipFile(ctx, entry)
			if err != nil {
				return err
			}
			item.Source = source
			staged.files = append(staged.files, source)
			paths = append(paths, item.Path)
		}
		files = append(files, item)
	}
	slices.Sort(paths)
	var expected string
	state := func() (skillConflicts, error) {
		version, existing, err := s.Blobs.PackStickerImportState(ctx, actor, id, paths)
		expected = version
		marker := []blob.TreeUpdate{{Root: "/"}}
		result := conflictRevision(actor+"\x00"+id, filename, archive.SHA256, marker, map[string]string{"/": version})
		result.Conflicts = make([]string, 0, len(existing))
		for _, name := range existing {
			result.Conflicts = append(result.Conflicts, strings.TrimPrefix(name, "/"))
		}
		return result, err
	}
	return applyPackImport(requested, state, func() error {
		return s.Blobs.MergePackStickerTree(ctx, actor, id, files, expected)
	})
}

func applyPackImport(requested string, state func() (skillConflicts, error), apply func() error) error {
	conflicts, err := state()
	if err != nil {
		return err
	}
	if requested == "" && len(conflicts.Conflicts) > 0 || requested != "" && requested != conflicts.Revision {
		return conflicts
	}
	if err := apply(); !errors.Is(err, blob.ErrVersionConflict) {
		return err
	}
	conflicts, err = state()
	if err != nil {
		return err
	}
	return conflicts
}
