package server

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"clara/internal/blob"
)

func archiveComponent(name string) bool {
	return name != "" && name != "." && name != ".." && utf8.ValidString(name) &&
		!strings.ContainsAny(name, `/\:`) && strings.IndexFunc(name, unicode.IsControl) < 0
}

func skillID(name string) bool {
	return archiveComponent(name) && name != "__MACOSX" && name != ".DS_Store" && len(name) <= 255
}

func libraryZipEntries(source io.ReaderAt, size int64, store *blob.Store) (map[string]*zip.File, error) {
	archive, err := zip.NewReader(source, size)
	if err != nil {
		return nil, fs.ErrInvalid
	}
	limits := store.Limits()
	maxFile := store.MaxUploadBytes()
	if len(archive.File) > limits.TreeEntries {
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
		if file.UncompressedSize64 > uint64(maxFile) || file.UncompressedSize64 > uint64(limits.TreeBytes)-expanded {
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

func parseSkills(ctx context.Context, archive *blob.StagedContent, filename string, store *blob.Store) (_ *skillUpload, resultErr error) {
	file, err := archive.Open()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	entries, err := libraryZipEntries(file, archive.Size, store)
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
		mode := entry.Mode()
		id, relative := rootID, name
		if id == "" {
			id, relative, _ = strings.Cut(name, "/")
			if !skillID(id) || relative == "" && !mode.IsDir() {
				return nil, fs.ErrInvalid
			}
		}
		if len(id)+len(relative)+2 > 4096 {
			return nil, fs.ErrInvalid
		}
		item := blob.TreeFile{Path: "/" + relative, Mode: mode.Type() | mode.Perm()}
		if mode.IsRegular() {
			source, err := stageLibraryZipFile(ctx, entry)
			if err != nil {
				return nil, err
			}
			upload.files = append(upload.files, source)
			if relative == "SKILL.md" {
				if err := validateSkillManifest(ctx, source); err != nil {
					return nil, err
				}
			}
			item.Source = source
		}
		groups[id] = append(groups[id], item)
	}
	upload.updates = make([]blob.TreeUpdate, 0, len(groups))
	for id, files := range groups {
		upload.updates = append(upload.updates, blob.TreeUpdate{Root: "/" + id, Files: files})
	}
	slices.SortFunc(upload.updates, func(a, b blob.TreeUpdate) int { return strings.Compare(a.Root, b.Root) })
	return upload, nil
}

func stageLibraryZipFile(ctx context.Context, entry *zip.File) (*blob.StagedContent, error) {
	reader, err := entry.Open()
	if err != nil {
		return nil, fs.ErrInvalid
	}
	source, err := blob.StageContent(ctx, reader, int64(entry.UncompressedSize64))
	if err = errors.Join(err, reader.Close()); err == nil && uint64(source.Size) == entry.UncompressedSize64 {
		return source, nil
	}
	if source != nil {
		_ = source.Close()
	}
	var fileError *os.PathError
	if ctx.Err() != nil || errors.As(err, &fileError) {
		return nil, err
	}
	return nil, fs.ErrInvalid
}

func validateSkillManifest(ctx context.Context, source *blob.StagedContent) error {
	file, err := source.Open()
	if err != nil {
		return err
	}
	defer file.Close()
	return blob.ValidateSkillManifest(ctx, file)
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
