package blob

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

func (s Scope) validatePackPath(name string, directory bool) error {
	if !s.isPack() {
		return nil
	}
	relative, nested := strings.CutPrefix(name, packRoot(name)+"/")
	if !nested {
		if directory {
			return nil
		}
		return fs.ErrPermission
	}
	first, _, grouped := strings.Cut(relative, "/")
	if first == "__MACOSX" || s == SkillPacks && (len(first) > 255 || !grouped && !directory) {
		return fs.ErrInvalid
	}
	for part := range strings.SplitSeq(relative, "/") {
		if part == ".DS_Store" || strings.ContainsRune(part, ':') || strings.ContainsFunc(part, unicode.IsControl) {
			return fs.ErrInvalid
		}
	}
	return nil
}

func packSkillManifest(name string) bool {
	return path.Base(name) == "SKILL.md" && strings.Count(name, "/") == 3
}

func ValidateSkillManifest(ctx context.Context, reader io.Reader) error {
	input := bufio.NewReader(reader)
	nonempty := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		value, size, err := input.ReadRune()
		if errors.Is(err, io.EOF) {
			if nonempty {
				return nil
			}
			return fs.ErrInvalid
		}
		if err != nil {
			return err
		}
		if value == 0 || value == utf8.RuneError && size == 1 {
			return fs.ErrInvalid
		}
		nonempty = nonempty || !unicode.IsSpace(value)
	}
}

func validateSkillSource(ctx context.Context, source contentSource) error {
	reader, err := source.open()
	if err != nil {
		return err
	}
	return errors.Join(ValidateSkillManifest(ctx, reader), reader.Close())
}

func validateSkillTreeFile(ctx context.Context, item TreeFile) error {
	if item.Source != nil {
		return validateSkillSource(ctx, item.Source.source())
	}
	return ValidateSkillManifest(ctx, bytes.NewReader(item.Body))
}

func (s *ScopedStore) validateMovedPackEntry(ctx context.Context, entry fileEntry) error {
	if err := s.kind.validatePackPath(entry.Path, entry.Mode.IsDir()); err != nil {
		return err
	}
	if s.kind != SkillPacks || entry.digest == nil || !packSkillManifest(entry.Path) || packSkillManifest(entry.oldPath) {
		return nil
	}
	reader, err := s.openVerified(ctx, *entry.digest, entry.Size, entry.checksum)
	if err != nil {
		return err
	}
	return errors.Join(ValidateSkillManifest(ctx, reader), reader.Close())
}
