package tool

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"clara/pkg/core"
	"clara/pkg/tool/fs"
	"clara/pkg/tool/fs/hashline"
)

type readInput struct {
	Path       string `json:"path" description:"file path"`
	Anchored   bool   `json:"anchored,omitempty" description:"add a Hashline snapshot tag and line numbers"`
	Offset     int    `json:"offset,omitempty" description:"1-based first line to show"`
	Limit      int    `json:"limit,omitempty" description:"maximum lines to show"`
	ByteOffset int64  `json:"byte_offset,omitempty" description:"resume an unanchored read at this zero-based UTF-8 byte position instead of a line offset"`
}

func (s *Files) Read() Tool {
	return Func(Definition{
		Name:        "read",
		Description: fmt.Sprintf("Read text in pages. For long files or lines continue with byte_offset from the result. For edits set anchored=true, copy the first line ([path#TAG]) into edit and use the visible line numbers without trailing colons. Anchored editing requires a snapshot of at most %d MiB.", readLimit>>20),
		Effects:     []Effect{EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in readInput) (Result, error) {
		target, err := s.cleanPath(in.Path)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		if in.ByteOffset < 0 || in.ByteOffset != 0 && (in.Anchored || in.Offset != 0) {
			return ErrorResult("byte_offset requires an unanchored read without offset."), nil
		}
		size := max(utf8.UTFMax, core.ToolLimitsFrom(ctx).OutputBytes)
		var text string
		if in.Anchored {
			text, err = s.readSnapshot(ctx, target, in, size)
		} else {
			text, err = s.readPage(ctx, target, in, size)
		}
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		rules, err := s.rulesFor(ctx, target, true)
		if err != nil {
			return Result{}, err
		}
		if rules != "" {
			text += "\n\nApplicable project instructions:\n" + rules
		}
		s.rememberRules(ctx, target, rules, text)
		return Result{Type: "text", Content: text, Paged: true}, nil
	})
}

func (s *Files) readPage(ctx context.Context, target fs.Path, in readInput, size int) (string, error) {
	entry, err := s.service.FS.Stat(ctx, target)
	if err != nil {
		return "", err
	}
	if entry.IsDir {
		return "", errors.New("path is a directory. Use list")
	}
	start := in.ByteOffset
	file, err := s.service.FS.Open(ctx, target)
	if err != nil {
		return "", err
	}
	defer file.Close()
	if start > 0 {
		if seeker, ok := file.(io.Seeker); ok {
			_, err = seeker.Seek(start, io.SeekStart)
		} else {
			_, err = io.CopyN(io.Discard, file, start)
		}
		if err != nil {
			return "", err
		}
	}
	reader := bufio.NewReader(file)
	for line := 1; line < in.Offset; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		part, err := reader.ReadSlice('\n')
		start += int64(len(part))
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err == io.EOF {
			return "", fmt.Errorf("offset %d is beyond the file", in.Offset)
		}
		if err != nil {
			return "", err
		}
		line++
	}
	data, err := io.ReadAll(io.LimitReader(reader, int64(size)+1))
	if err != nil {
		return "", err
	}
	if len(data) == 0 && start != 0 {
		return "", errors.New("offset is beyond the file")
	}
	end := min(size, len(data))
	if in.Limit > 0 {
		line := 0
		for i, b := range data[:end] {
			if b == '\n' {
				line++
				if line == in.Limit {
					end = i + 1
					break
				}
			}
		}
	}
	for end > 0 && end < len(data) && !utf8.RuneStart(data[end]) {
		end--
	}
	if end == 0 && len(data) > 0 || !utf8.Valid(data[:end]) || bytes.IndexByte(data[:end], 0) >= 0 {
		return "", errors.New("file is binary or the offset splits a UTF-8 character. Use image_view for images or document tools for office files")
	}
	text := string(data[:end])
	if end < len(data) {
		next := start + int64(end)
		return fmt.Sprintf("%s\n[bytes %d..%d of %d, exclusive end. Continue read with byte_offset=%d]", text, start, next, entry.Size, next), nil
	}
	if start == 0 {
		text = strings.TrimSuffix(text, "\n")
	}
	return text, ctx.Err()
}

func (s *Files) readSnapshot(ctx context.Context, target fs.Path, in readInput, size int) (string, error) {
	view, err := s.service.View(ctx, target, readLimit)
	if err != nil {
		return "", err
	}
	if view.Entry.IsDir {
		return "", errors.New("path is a directory. Use list")
	}
	if view.Truncated {
		return "", fmt.Errorf("file exceeds the %d MiB anchored snapshot limit. Use read without anchored for inspection", readLimit>>20)
	}
	if view.Binary {
		return "", errors.New("file is binary. Use image_view for images or document tools for office files")
	}
	parsed, err := hashline.ParseText(view.Text)
	if err != nil {
		return "", err
	}
	lines := parsed.Lines
	start := max(in.Offset, 1) - 1
	if start >= max(1, len(lines)) {
		return "", fmt.Errorf("offset %d is beyond the %d-line file", in.Offset, len(lines))
	}
	end := len(lines)
	if in.Limit > 0 {
		end = start + min(in.Limit, end-start)
	}
	next, _ := fitAnchorRows(lines, start, end, size-anchorHeaderBytes(target))
	if next == start && end > start {
		return "", fmt.Errorf("line %d exceeds the anchored output page. Use unanchored read with offset=%d to inspect it in parts", start+1, start+1)
	}
	text := s.anchoredSection(target, view.Text, lines, start, next)
	if next < end {
		text += fmt.Sprintf("\n[lines %d..%d of %d. Continue anchored read with offset=%d]", start+1, next, len(lines), next+1)
	}
	return text, nil
}
