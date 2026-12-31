package blob

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"path"
	"strings"

	ent "clara/ent/cloud"
	"clara/pkg/util/frontmatter"
)

func isSkillHeader(header string) bool {
	if header == "" {
		return false
	}
	meta := readDocumentLabels(header)
	return meta.Type == "skill" || meta.Type == "" && (meta.Title != "" || meta.Name != "")
}

func okfTitle(name, header string) (string, bool) {
	if header == "" || !strings.EqualFold(path.Ext(name), ".md") {
		return "", false
	}
	if skillManifestPath(name) && isSkillHeader(header) {
		if path.Dir(name) == "/" {
			return "", false
		}
		return path.Base(path.Dir(name)), true
	}
	if kind := readDocumentLabels(header).Type; kind == "page" || kind == "memory" {
		return strings.TrimSuffix(path.Base(name), path.Ext(name)), true
	}
	return "", false
}

// Only rewrite the front matter. The body may be a large stream on disk.
func normalizedPrefix(name string, prefix []byte) ([]byte, bool, error) {
	title, ok := okfTitle(name, string(prefix))
	if !ok {
		return prefix, false, nil
	}
	if title == "" {
		return nil, false, fs.ErrInvalid
	}
	doc, fields := frontmatter.Parse(string(prefix), documentFrontmatterLimit)
	if doc.Header == "" {
		return prefix, false, nil
	}
	skill := skillManifestPath(name) && isSkillHeader(doc.Header)
	if fields["title"] == title && (!skill || fields["name"] == nil || fields["name"] == title) {
		return prefix, false, nil
	}
	fields["title"] = title
	if skill && fields["name"] != nil {
		fields["name"] = title
	}
	h, err := frontmatter.Encode(doc.Delimiter, fields)
	if err != nil {
		return nil, false, err
	}
	if len(h) > documentFrontmatterLimit {
		return nil, false, ErrTreeLimit
	}
	return append([]byte(h), prefix[len(doc.Header):]...), true, nil
}

func normalizeOKFReader(name string, reader io.Reader) (io.Reader, error) {
	if !strings.EqualFold(path.Ext(name), ".md") {
		return reader, nil
	}
	prefix, err := io.ReadAll(io.LimitReader(reader, documentFrontmatterLimit))
	if err != nil {
		return nil, err
	}
	prefix, _, err = normalizedPrefix(name, prefix)
	if err != nil {
		return nil, err
	}
	return io.MultiReader(bytes.NewReader(prefix), reader), nil
}

func (s *storage) normalizeSource(ctx context.Context, name string, source contentSource) (contentSource, *StagedContent, error) {
	if !strings.EqualFold(path.Ext(name), ".md") || source.stage != nil {
		return source, nil, nil
	}
	f, err := source.open()
	if err != nil {
		return source, nil, err
	}
	defer f.Close()
	prefix, err := io.ReadAll(io.LimitReader(f, documentFrontmatterLimit))
	if err != nil {
		return source, nil, err
	}
	prefix, changed, err := normalizedPrefix(name, prefix)
	if err != nil || !changed {
		return source, nil, err
	}
	staged, err := stageContent(ctx, io.MultiReader(bytes.NewReader(prefix), f), s.MaxUploadBytes(), s)
	if err != nil {
		return source, nil, err
	}
	return staged.source(), staged, nil
}

func (s *ScopedStore) syncMovedTitles(ctx context.Context, tx *ent.Tx, account string, entries []fileEntry, uploads *[]string) error {
	if s.kind != Space {
		return nil
	}
	for _, e := range entries {
		if e.digest == nil || e.header == "" {
			continue
		}
		if title, ok := okfTitle(e.Path, e.header); !ok || title == readDocumentLabels(e.header).Title {
			continue
		}
		if err := s.syncMovedTitle(ctx, tx, account, e.Path, uploads); err != nil {
			return err
		}
	}
	return nil
}

func (s *ScopedStore) syncMovedTitle(ctx context.Context, tx *ent.Tx, account, name string, uploads *[]string) error {
	entry, err := s.findFile(ctx, tx.Client(), account, name)
	if err != nil {
		return err
	}
	original, err := s.openVerified(ctx, *entry.digest, entry.Size, entry.checksum)
	if err != nil {
		return err
	}
	defer original.Close()
	normalized, err := normalizeOKFReader(name, original)
	if err != nil {
		return err
	}
	staged, err := stageContent(ctx, normalized, s.MaxUploadBytes(), s.storage)
	if err != nil {
		return err
	}
	defer staged.Close()
	_, err = s.replaceFileSource(ctx, tx, account, entry, staged.source(), uploads)
	return err
}
