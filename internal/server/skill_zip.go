package server

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"clara-cloud/internal/blob"
)

func archiveComponent(name string) bool {
	return name != "" && name != "." && name != ".." && utf8.ValidString(name) &&
		!strings.ContainsAny(name, `/\:`) && strings.IndexFunc(name, unicode.IsControl) < 0
}

func skillID(name string) bool {
	return archiveComponent(name) && name != "__MACOSX" && name != ".DS_Store" && len(name) <= 255
}

func zipSkillEntries(body []byte, maxFile int64) (map[string]*zip.File, error) {
	archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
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

func parseSkills(ctx context.Context, body []byte, filename string, maxFile int64) ([]blob.TreeUpdate, error) {
	entries, err := zipSkillEntries(body, maxFile)
	if err != nil {
		return nil, err
	}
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
			item.Body, err = io.ReadAll(io.LimitReader(reader, int64(entry.UncompressedSize64)+1))
			if errors.Join(err, reader.Close()) != nil || uint64(len(item.Body)) != entry.UncompressedSize64 {
				return nil, fs.ErrInvalid
			}
			if relative == "SKILL.md" && (len(bytes.TrimSpace(item.Body)) == 0 || !utf8.Valid(item.Body) || bytes.IndexByte(item.Body, 0) != -1) {
				return nil, fs.ErrInvalid
			}
		}
		groups[id] = append(groups[id], item)
	}
	if len(groups) == 0 {
		return nil, fs.ErrInvalid
	}
	updates := make([]blob.TreeUpdate, 0, len(groups))
	for id, files := range groups {
		updates = append(updates, blob.TreeUpdate{Root: "/" + id, Files: files})
	}
	slices.SortFunc(updates, func(a, b blob.TreeUpdate) int { return strings.Compare(a.Root, b.Root) })
	return updates, nil
}

type skillConflicts struct {
	Conflicts []string `json:"conflicts"`
	Revision  string   `json:"revision"`
}

func conflictRevision(account, filename string, body []byte, updates []blob.TreeUpdate, versions map[string]string) skillConflicts {
	hash := sha256.New()
	_, _ = fmt.Fprintf(hash, "%s\x00%s\x00%x", account, filename, sha256.Sum256(body))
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
	body, err := libraryBody(w, r, blob.MaxTreeBytes)
	if err != nil {
		return
	}
	args := r.URL.Query()
	filename := args.Get("name")
	ctx := r.Context()
	updates, err := parseSkills(ctx, body, filename, s.Blobs.MaxFileBytes())
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	roots := make([]string, 0, len(updates))
	for _, item := range updates {
		roots = append(roots, item.Root)
	}
	store := s.Blobs.Scope(blob.Skills)
	versions, err := store.TreeVersions(ctx, account, roots)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	conflicts := conflictRevision(account, filename, body, updates, versions)
	requested := args.Get("revision")
	if requested == "" && len(conflicts.Conflicts) > 0 || requested != "" && requested != conflicts.Revision {
		libraryJSON(w, http.StatusConflict, conflicts)
		return
	}
	for i := range updates {
		updates[i].Expected = versions[updates[i].Root]
	}
	if err := store.ReplaceTrees(ctx, account, updates); err != nil {
		if !errors.Is(err, blob.ErrVersionConflict) {
			s.libraryError(w, r, err)
			return
		}
		versions, err = store.TreeVersions(ctx, account, roots)
		if err != nil {
			s.libraryError(w, r, err)
			return
		}
		libraryJSON(w, http.StatusConflict, conflictRevision(account, filename, body, updates, versions))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type zipBuffer struct{ bytes.Buffer }

func (b *zipBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > blob.MaxTreeBytes {
		return 0, blob.ErrTreeLimit
	}
	return b.Buffer.Write(p)
}

func encodeSkills(ctx context.Context, roots []string, trees map[string]blob.Tree) ([]byte, error) {
	var output zipBuffer
	archive := zip.NewWriter(&output)
	for _, root := range roots {
		tree, exists := trees[root]
		if !exists {
			return nil, fs.ErrNotExist
		}
		for _, entry := range tree.Files {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			name := strings.TrimPrefix(root, "/")
			if entry.Path != "/" {
				name += entry.Path
			}
			header := zip.FileHeader{Name: name, Method: zip.Deflate}
			if entry.Mode.IsDir() {
				header.Name += "/"
				header.Method = zip.Store
			}
			header.SetMode(entry.Mode)
			writer, err := archive.CreateHeader(&header)
			if err != nil {
				return nil, err
			}
			if _, err := writer.Write(entry.Body); err != nil {
				return nil, err
			}
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func (s *Server) downloadSkills(w http.ResponseWriter, r *http.Request, account string) {
	ids := r.URL.Query()["id"]
	if len(ids) == 0 || len(ids) > blob.MaxTreeEntries {
		s.libraryError(w, r, fs.ErrInvalid)
		return
	}
	roots := make([]string, 0, len(ids))
	for _, id := range ids {
		if !skillID(id) {
			s.libraryError(w, r, fs.ErrInvalid)
			return
		}
		roots = append(roots, "/"+id)
	}
	slices.Sort(roots)
	roots = slices.Compact(roots)
	trees, err := s.Blobs.Scope(blob.Skills).ReadTrees(r.Context(), account, roots)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	body, err := encodeSkills(r.Context(), roots, trees)
	if err != nil {
		s.libraryError(w, r, err)
		return
	}
	name := "skills.zip"
	if len(roots) == 1 {
		name = path.Base(roots[0]) + ".zip"
	}
	serveDownload(w, r, name, time.Time{}, body)
}
