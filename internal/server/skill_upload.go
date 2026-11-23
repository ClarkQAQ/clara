package server

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"clara-cloud/internal/apperror"
	"clara-cloud/internal/blob"
)

func archiveComponent(name string) bool {
	return name != "" && name != "." && name != ".." && utf8.ValidString(name) &&
		!strings.ContainsAny(name, `/\:`) && strings.IndexFunc(name, unicode.IsControl) < 0
}

func skillID(name string) bool {
	return archiveComponent(name) && name != "__MACOSX" && name != ".DS_Store" && len(name) <= 255
}

func zipSkillEntries(source io.ReaderAt, size, maxFile int64) (map[string]*zip.File, error) {
	archive, err := zip.NewReader(source, size)
	if err != nil || len(archive.File) == 0 {
		return nil, fs.ErrInvalid
	}
	if len(archive.File) > blob.MaxTreeEntries {
		return nil, blob.ErrTreeLimit
	}
	entries := make(map[string]*zip.File, len(archive.File))
	seen := make(map[string]bool, len(archive.File))
	var expanded uint64
	for _, file := range archive.File {
		name := strings.TrimSuffix(file.Name, "/")
		if len(name) >= 4096 || slices.ContainsFunc(strings.Split(name, "/"), func(part string) bool { return !archiveComponent(part) }) || seen[name] || file.Flags&1 != 0 {
			return nil, fs.ErrInvalid
		}
		seen[name] = true
		mode := file.Mode()
		if !mode.IsRegular() && mode.Type() != fs.ModeDir || mode.IsDir() && file.UncompressedSize64 != 0 {
			return nil, fs.ErrInvalid
		}
		if file.UncompressedSize64 > uint64(maxFile) || file.UncompressedSize64 > blob.MaxTreeBytes-expanded {
			return nil, blob.ErrTreeLimit
		}
		expanded += file.UncompressedSize64
		if name == "__MACOSX" || strings.HasPrefix(name, "__MACOSX/") || path.Base(name) == ".DS_Store" {
			continue
		}
		entries[name] = file
	}
	for name := range entries {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if entry := entries[parent]; entry != nil && !entry.Mode().IsDir() {
				return nil, fs.ErrInvalid
			}
		}
	}
	return entries, nil
}

type skillUpload struct {
	updates []blob.TreeUpdate
	files   []*blob.StagedContent
}

func (u *skillUpload) close() {
	for _, file := range u.files {
		_ = file.Close()
	}
}

func parseSkills(ctx context.Context, archive *blob.StagedContent, filename string, maxFile int64) (_ *skillUpload, resultErr error) {
	file, err := archive.Open()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	entries, err := zipSkillEntries(file, archive.Size, maxFile)
	if err != nil {
		return nil, err
	}
	upload := &skillUpload{}
	defer func() {
		if resultErr != nil {
			upload.close()
		}
	}()
	groups := make(map[string][]blob.TreeFile)
	rootManifest := entries["SKILL.md"]
	rootID := ""
	if rootManifest != nil && rootManifest.Mode().IsRegular() {
		extension := path.Ext(filename)
		rootID = strings.TrimSuffix(filename, extension)
		if !strings.EqualFold(extension, ".zip") || !skillID(rootID) {
			return nil, fs.ErrInvalid
		}
	}
	for name, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		id, relative := rootID, name
		if id == "" {
			id, relative, _ = strings.Cut(name, "/")
			if !skillID(id) {
				return nil, fs.ErrInvalid
			}
			manifest := entries[id+"/SKILL.md"]
			if manifest == nil || !manifest.Mode().IsRegular() {
				return nil, fs.ErrInvalid
			}
		}
		if len(id)+len(relative)+2 > 4096 {
			return nil, fs.ErrInvalid
		}
		mode := entry.Mode()
		item := blob.TreeFile{Path: "/" + relative, Mode: mode.Type() | mode.Perm()}
		if mode.IsRegular() {
			reader, err := entry.Open()
			if err != nil {
				return nil, fs.ErrInvalid
			}
			source, err := blob.StageContent(ctx, reader, int64(entry.UncompressedSize64))
			if source != nil {
				upload.files = append(upload.files, source)
			}
			if err = errors.Join(err, reader.Close()); err != nil {
				var fileError *os.PathError
				if ctx.Err() != nil || errors.As(err, &fileError) {
					return nil, err
				}
				return nil, fs.ErrInvalid
			}
			if uint64(source.Size) != entry.UncompressedSize64 {
				return nil, fs.ErrInvalid
			}
			if relative == "SKILL.md" {
				if err := validateSkillManifest(ctx, source); err != nil {
					return nil, err
				}
			}
			item.Source = source
		}
		groups[id] = append(groups[id], item)
	}
	if len(groups) == 0 {
		return nil, fs.ErrInvalid
	}
	upload.updates = make([]blob.TreeUpdate, 0, len(groups))
	for id, files := range groups {
		upload.updates = append(upload.updates, blob.TreeUpdate{Root: "/" + id, Files: files})
	}
	slices.SortFunc(upload.updates, func(a, b blob.TreeUpdate) int { return strings.Compare(a.Root, b.Root) })
	return upload, nil
}

func validateSkillManifest(ctx context.Context, source *blob.StagedContent) error {
	file, err := source.Open()
	if err != nil {
		return err
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	valid := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		value, size, err := reader.ReadRune()
		if errors.Is(err, io.EOF) {
			if !valid {
				return fs.ErrInvalid
			}
			return nil
		}
		if err != nil {
			return err
		}
		if value == 0 || value == utf8.RuneError && size == 1 {
			return fs.ErrInvalid
		}
		valid = valid || !unicode.IsSpace(value)
	}
}

type skillConflicts struct {
	Conflicts []string `json:"conflicts"`
	Revision  string   `json:"revision"`
}

func (skillConflicts) Error() string { return "skill upload conflict" }

func conflictRevision(account, filename, archiveHash string, updates []blob.TreeUpdate, versions map[string]string) skillConflicts {
	hash := sha256.New()
	_, _ = fmt.Fprintf(hash, "%s\x00%s\x00%s", account, filename, archiveHash)
	result := skillConflicts{Conflicts: []string{}}
	for _, item := range updates {
		version := versions[item.Root]
		_, _ = fmt.Fprintf(hash, "\x00%s\x00%s", item.Root, version)
		if version != "" {
			result.Conflicts = append(result.Conflicts, strings.TrimPrefix(item.Root, "/"))
		}
	}
	result.Revision = hex.EncodeToString(hash.Sum(nil))
	return result
}

func (s *Server) uploadSkills(w http.ResponseWriter, r *http.Request, account string) {
	ctx := r.Context()
	archive, err := blob.StageContent(ctx, http.MaxBytesReader(w, r.Body, blob.MaxTreeBytes), blob.MaxTreeBytes)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) || errors.Is(err, io.ErrUnexpectedEOF) {
			apperror.WriteHTTP(w, http.StatusRequestEntityTooLarge, "file_too_large_or_incomplete", "The file exceeds the size limit or was not uploaded completely")
		} else {
			s.libraryError(w, r, err)
		}
		return
	}
	defer archive.Close()
	args := r.URL.Query()
	if err := s.importSkillArchive(ctx, account, archive, args.Get("name"), args.Get("revision")); err != nil {
		var conflicts skillConflicts
		if errors.As(err, &conflicts) {
			libraryJSON(w, http.StatusConflict, conflicts)
			return
		}
		s.libraryError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) importSkillArchive(ctx context.Context, account string, archive *blob.StagedContent, filename, requested string) error {
	parsed, err := parseSkills(ctx, archive, filename, s.Blobs.MaxFileBytes())
	if err != nil {
		return err
	}
	defer parsed.close()
	updates := parsed.updates
	roots := make([]string, 0, len(updates))
	for _, item := range updates {
		roots = append(roots, item.Root)
	}
	store := s.Blobs.Scope(blob.Skills)
	versions, err := store.TreeVersions(ctx, account, roots)
	if err != nil {
		return err
	}
	conflicts := conflictRevision(account, filename, archive.SHA256, updates, versions)
	if requested == "" && len(conflicts.Conflicts) > 0 || requested != "" && requested != conflicts.Revision {
		return conflicts
	}
	for i := range updates {
		updates[i].Expected = versions[updates[i].Root]
	}
	err = store.ReplaceTrees(ctx, account, updates)
	if !errors.Is(err, blob.ErrVersionConflict) {
		return err
	}
	versions, err = store.TreeVersions(ctx, account, roots)
	if err != nil {
		return err
	}
	return conflictRevision(account, filename, archive.SHA256, updates, versions)
}
