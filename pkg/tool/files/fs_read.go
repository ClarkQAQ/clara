package files

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf8"

	"clara/pkg/core"
	"clara/pkg/tool"
	"clara/pkg/tool/fs"
	imagefile "clara/pkg/tool/fs/image"
	"golang.org/x/text/unicode/norm"
)

type readInput struct {
	Path       string   `json:"path,omitempty" description:"File path. Supply exactly one of path or ref."`
	Ref        string   `json:"ref,omitempty" description:"Saved tool output reference, including fullOutputPath from shell. Resume with byte_offset."`
	Offset     float64  `json:"offset,omitempty" description:"First text line, starting at 1. Omit when resuming with byte_offset."`
	Limit      *float64 `json:"limit,omitempty" description:"Text lines to read from the selected position. Omit for a full page. Zero returns no lines."`
	ByteOffset int64    `json:"byte_offset,omitempty" minimum:"0" description:"Zero-based UTF-8 byte position in the file. Zero is equivalent to omitting byte_offset. For nonzero positions omit offset."`
}

func (s *Files) Read() tool.Tool {
	return tool.Func(tool.Definition{
		Name:         "read",
		Description:  "Read a page of UTF-8 text from a file path or a saved output ref. Use offset for lines or byte_offset for bytes. Continue with the position in the separate paging note.",
		OutputSchema: tool.TextSchema(),
		Effects:      []tool.Effect{tool.EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in readInput) (tool.Result, error) {
		if (in.Ref == "") == (in.Path == "") {
			return tool.ErrorResult("Specify exactly one of path or ref."), nil
		}
		if in.Ref != "" {
			if in.Offset != 0 || in.Limit != nil {
				return tool.ErrorResult("Use byte_offset alone with ref."), nil
			}
			limits := core.ToolLimitsFrom(ctx)
			if limits.Store == nil {
				return tool.ErrorResult("Output storage is unavailable."), nil
			}
			text, err := limits.Store.Get(ctx, in.Ref)
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			if in.ByteOffset > int64(len(text)) {
				return tool.ErrorResult("Invalid output byte_offset."), nil
			}
			page, err := core.OutputPage(text, in.Ref, int(in.ByteOffset), limits.OutputBytes)
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			result := tool.TextResult(page)
			result.Paged = true
			return result, nil
		}
		if in.ByteOffset != 0 && in.Offset != 0 {
			return tool.ErrorResult("offset and byte_offset cannot both be nonzero. Use offset for lines or byte_offset for bytes."), nil
		}
		target, path, err := s.existingPath(ctx, in.Path)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		result, err := s.readPage(ctx, target, path, in)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		rules, err := s.rulesFor(ctx, target, true)
		if err != nil {
			return tool.Result{}, err
		}
		if rules != "" {
			note := "Applicable project instructions:\n" + rules
			result.Content += "\n\n" + note
			if result.ScriptDiagnostic != "" {
				result.ScriptDiagnostic += "\n\n"
			}
			result.ScriptDiagnostic += note
		}
		s.rememberRules(ctx, rules, result.Content)
		result.Paged = true
		return result, nil
	})
}

func (s *Files) readPage(ctx context.Context, target fs.Path, path string, in readInput) (tool.Result, error) {
	entry, err := s.service.FS.Stat(ctx, target)
	if err != nil {
		return tool.Result{}, err
	}
	for attempt := 0; ; attempt++ {
		result, readErr := s.readSnapshot(ctx, target, path, in, entry)
		if ctx.Err() != nil {
			return tool.Result{}, ctx.Err()
		}
		after, err := s.service.FS.Stat(ctx, target)
		if err != nil {
			return tool.Result{}, err
		}
		unchanged := entry.Size == after.Size && entry.ModTime.Equal(after.ModTime)
		if unchanged || (after.Size > entry.Size && readErr == nil) {
			return result, readErr
		}
		if attempt > 0 {
			return tool.Result{}, fmt.Errorf("%s changed while it was read", path)
		}
		entry = after
	}
}

func (s *Files) readSnapshot(ctx context.Context, target fs.Path, path string, in readInput, entry fs.Entry) (tool.Result, error) {
	if entry.IsDir {
		return tool.Result{}, fmt.Errorf("path %q is a directory. Use shell for entries or read a file path", path)
	}
	if !entry.Mode.IsRegular() && !entry.IsLink {
		return tool.Result{}, errors.New("path is not a file")
	}
	file, err := s.service.FS.Open(ctx, target)
	if err != nil {
		return tool.Result{}, err
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	head, _ := reader.Peek(512)
	if imagefile.HasImageHeader(head) {
		return tool.Result{}, errors.New("file is an image. Use view with the same path on an image-capable model")
	}
	start := in.ByteOffset
	if start > 0 {
		if seeker, ok := file.(io.Seeker); ok {
			_, err = seeker.Seek(start, io.SeekStart)
			reader.Reset(file)
		} else {
			_, err = io.CopyN(io.Discard, reader, start)
		}
		if errors.Is(err, io.EOF) {
			return tool.Result{}, fmt.Errorf("byte_offset %d is beyond end of file (%d bytes)", in.ByteOffset, entry.Size)
		}
		if err != nil {
			return tool.Result{}, err
		}
	} else if bytes.HasPrefix(head, []byte("\ufeff")) {
		_, _ = reader.Discard(3)
		start = 3
	}
	startIndex := math.Max(0, in.Offset-1)
	for line := 1; float64(line) <= math.Trunc(startIndex); {
		if err := ctx.Err(); err != nil {
			return tool.Result{}, err
		}
		part, err := reader.ReadSlice('\n')
		start += int64(len(part))
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err == io.EOF {
			return tool.Result{}, fmt.Errorf("offset %g is beyond end of file (%d lines total)", in.Offset, line)
		}
		if err != nil {
			return tool.Result{}, err
		}
		line++
	}
	size := max(utf8.UTFMax, core.ToolLimitsFrom(ctx).OutputBytes)
	data, err := io.ReadAll(io.LimitReader(reader, int64(size)+1))
	if err != nil {
		return tool.Result{}, err
	}
	if in.ByteOffset > 0 {
		if len(data) == 0 {
			return tool.Result{}, fmt.Errorf("byte_offset %d is at or beyond end of file (%d bytes)", in.ByteOffset, entry.Size)
		}
		if !utf8.RuneStart(data[0]) {
			return tool.Result{}, fmt.Errorf("byte_offset %d splits a UTF-8 character. Use a byte_offset at a character boundary", in.ByteOffset)
		}
	}
	lineStart := int(math.Trunc(startIndex)) + 1
	selected := math.Inf(1)
	if in.Limit != nil {
		selected = math.Trunc(startIndex+*in.Limit) - math.Trunc(startIndex)
	}
	end := min(len(data), size)
	newlines := bytes.Count(data, []byte{'\n'})
	total := newlines + 1
	// A negative slice end counts from EOF. Scan the remainder only if it
	// affects the selected range or a continuation needs a total line count.
	if in.ByteOffset == 0 && (float64(newlines) >= selected || len(data) > size && newlines > 0) {
		for {
			if err := ctx.Err(); err != nil {
				return tool.Result{}, err
			}
			_, err := reader.ReadSlice('\n')
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				return tool.Result{}, err
			}
			total++
		}
		if math.Trunc(startIndex)+selected < 0 {
			selected += float64(total + lineStart - 1)
		}
	}
	if selected <= 0 {
		if in.ByteOffset != 0 {
			return readText("", fmt.Sprintf("[No lines selected. Omit limit and continue with byte_offset=%d.]", in.ByteOffset)), nil
		}
		return readText("", fmt.Sprintf("[%d more lines in file. Use offset=%d to continue.]", total, lineStart)), nil
	}
	lines, last := 0, -1
	for i, b := range data {
		if b == '\n' {
			lines++
			last = i
			if float64(lines) == selected {
				break
			}
		}
	}
	note := ""
	limited := float64(lines) == selected
	if last >= 0 && in.ByteOffset == 0 && (len(data) > size || limited) {
		end = last
		next := lineStart + lines
		if limited {
			note = fmt.Sprintf("[%d more lines in file. Use offset=%d to continue.]", total-lines, next)
		} else {
			note = fmt.Sprintf("[Showing lines %d-%d of %d. Use offset=%d to continue.]", lineStart, next-1, lineStart+total-1, next)
		}
	} else {
		if limited {
			end = min(end, last+1)
		}
		for end > 0 && end < len(data) && !utf8.RuneStart(data[end]) {
			end--
		}
		if end < len(data) {
			next := start + int64(end)
			note = fmt.Sprintf("[bytes %d..%d of %d, exclusive end. Continue read with byte_offset=%d]", start, next, entry.Size, next)
		}
	}
	if !utf8.Valid(data[:end]) || bytes.IndexByte(data[:end], 0) >= 0 || end == 0 && len(data) > 0 && data[0] != '\n' {
		return tool.Result{}, errors.New("file is binary or invalid UTF-8. Use document tools for office files")
	}
	return readText(string(data[:end]), note), ctx.Err()
}

func readText(body, note string) tool.Result {
	result := tool.TextResult(body)
	result.ScriptValue = body
	result.ScriptDiagnostic = note
	if note != "" {
		result.Content += "\n" + note
	}
	return result
}

var screenshotTime = regexp.MustCompile(`(?i) (am|pm)\.`)
var unicodeSpaces = regexp.MustCompile("[\u00a0\u2000-\u200a\u202f\u205f\u3000]")

// Read, view and edit look up alternative macOS and Unicode spellings. Writes
// always name the supplied path, even when another spelling already exists.
func (s *Files) existingPath(ctx context.Context, raw string) (fs.Path, string, error) {
	written, err := s.filePath(raw)
	if err != nil {
		return "", "", err
	}
	seen := map[fs.Path]bool{written: true}
	original := raw
	u, isURL := fileURL(raw)
	if isURL {
		original = u.Path
	}
	for _, name := range []string{original, unicodeSpaces.ReplaceAllString(original, " ")} {
		nfd := norm.NFD.String(name)
		for _, variant := range []string{name, screenshotTime.ReplaceAllString(name, "\u202f$1."), nfd, strings.ReplaceAll(name, "'", "’"), strings.ReplaceAll(nfd, "'", "’")} {
			if variant == original {
				continue
			}
			if isURL {
				u.Path, u.RawPath = variant, ""
				variant = u.String()
			}
			target, err := s.filePath(variant)
			if err != nil {
				return "", "", err
			}
			if seen[target] {
				continue
			}
			if len(seen) == 1 {
				if _, err = s.service.FS.Stat(ctx, written); !missingFile(err) {
					return written, raw, err
				}
			}
			seen[target] = true
			if _, err = s.service.FS.Stat(ctx, target); !missingFile(err) {
				return target, variant, err
			}
		}
	}
	return written, raw, nil
}

func fileURL(raw string) (*url.URL, bool) {
	if !strings.HasPrefix(raw, "file://") {
		return nil, false
	}
	u, err := url.Parse(raw)
	return u, err == nil && utf8.ValidString(u.Path)
}

func (s *Files) filePath(raw string) (fs.Path, error) {
	if u, ok := fileURL(raw); ok {
		if u.Path == "" {
			return "", errors.New("file URL requires a path")
		}
		escaped := strings.ToLower(u.EscapedPath())
		if strings.Contains(escaped, "%2f") || runtime.GOOS == "windows" && strings.Contains(escaped, "%5c") {
			return "", errors.New("file URL contains an encoded path separator")
		}
		raw = u.Path
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			if runtime.GOOS != "windows" {
				return "", errors.New("non-local file URL")
			}
			raw = "//" + u.Host + raw
		} else if runtime.GOOS == "windows" && len(raw) > 2 && raw[0] == '/' && raw[2] == ':' {
			raw = raw[1:]
		}
	}
	return s.cleanPath(raw)
}
