package tool

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf8"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/fs"
	imagefile "clara/pkg/tool/fs/image"
	"golang.org/x/text/unicode/norm"
)

type readInput struct {
	Path       string   `json:"path" description:"file path"`
	Offset     float64  `json:"offset,omitempty" description:"1-based first line to show"`
	Limit      *float64 `json:"limit,omitempty" description:"maximum lines to show"`
	ByteOffset int64    `json:"byte_offset,omitempty" description:"resume a long line at this zero-based UTF-8 byte position instead of a line offset"`
}

type readImageOptionsKey struct{}

// WithReadImageOptions supplies model-specific image limits for the current call.
func WithReadImageOptions(ctx context.Context, options imagefile.Options) context.Context {
	return context.WithValue(ctx, readImageOptionsKey{}, options)
}

func (s *Files) Read() Tool {
	return Func(Definition{
		Name:        "read",
		Description: "Read text or an image. Use offset (one-based line number) and limit (line count). Continue with the reported offset for large files or byte_offset for long lines. Scripts receive the page text or an image block.",
		Effects:     []Effect{EffectRead}, ParallelSafe: true,
	}, func(ctx context.Context, in readInput) (Result, error) {
		target, path, err := s.existingPath(ctx, in.Path)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		if in.ByteOffset < 0 || in.ByteOffset != 0 && in.Offset != 0 {
			return ErrorResult("byte_offset requires a non-negative position without offset."), nil
		}
		result, err := s.readPage(ctx, target, path, in)
		if err != nil {
			return ErrorResult(err.Error()), nil
		}
		rules, err := s.rulesFor(ctx, target, true)
		if err != nil {
			return Result{}, err
		}
		if rules != "" {
			note := "Applicable project instructions:\n" + rules
			result.Content += "\n\n" + note
			if result.ScriptDiagnostic != "" {
				result.ScriptDiagnostic += "\n\n"
			}
			result.ScriptDiagnostic += note
		}
		s.rememberRules(ctx, target, rules, result.Content)
		result.Paged = true
		return result, nil
	})
}

func (s *Files) readPage(ctx context.Context, target fs.Path, path string, in readInput) (Result, error) {
	entry, err := s.service.FS.Stat(ctx, target)
	if err != nil {
		return Result{}, err
	}
	for attempt := 0; ; attempt++ {
		result, readErr := s.readSnapshot(ctx, target, path, in, entry)
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		after, err := s.service.FS.Stat(ctx, target)
		if err != nil {
			return Result{}, err
		}
		unchanged := entry.Size == after.Size && entry.ModTime.Equal(after.ModTime)
		if unchanged || (after.Size > entry.Size && readErr == nil && result.Type == "text") {
			return result, readErr
		}
		if attempt > 0 {
			return Result{}, fmt.Errorf("%s changed while it was read", path)
		}
		entry = after
	}
}

func (s *Files) readSnapshot(ctx context.Context, target fs.Path, path string, in readInput, entry fs.Entry) (Result, error) {
	if entry.IsDir {
		return Result{}, errors.New("path is a directory. Use list")
	}
	if !entry.Mode.IsRegular() && !entry.IsLink {
		return Result{}, errors.New("path is not a file")
	}
	file, err := s.service.FS.Open(ctx, target)
	if err != nil {
		return Result{}, err
	}
	defer file.Close()
	start := in.ByteOffset
	if start > 0 {
		if seeker, ok := file.(io.Seeker); ok {
			_, err = seeker.Seek(start, io.SeekStart)
		} else {
			_, err = io.CopyN(io.Discard, file, start)
		}
		if err != nil {
			return Result{}, err
		}
	}
	reader := bufio.NewReader(file)
	if start == 0 {
		head, _ := reader.Peek(512)
		if strings.HasPrefix(http.DetectContentType(head), "image/") || bytes.HasPrefix(head, []byte("II*\x00")) || bytes.HasPrefix(head, []byte("MM\x00*")) {
			options, ok := ctx.Value(readImageOptionsKey{}).(imagefile.Options)
			if !ok {
				options = s.ImageOptions
			}
			if options.MaxBytes <= 0 {
				options.MaxBytes = imagefile.DefaultMaxBytes
			}
			if entry.Size > options.MaxBytes {
				return Result{}, fmt.Errorf("image is larger than %d bytes", options.MaxBytes)
			}
			data, err := io.ReadAll(io.LimitReader(reader, options.MaxBytes+1))
			if err != nil {
				return Result{}, err
			}
			view, err := imagefile.Normalize(data, entry.Name, options)
			if err != nil {
				return Result{}, err
			}
			result := model.NewImageResponse(view.Data, view.MIME)
			result.ScriptDiagnostic = fmt.Sprintf("Read image file %s [%s].", path, view.MIME)
			result.Content = result.ScriptDiagnostic
			return result, nil
		}
		if bytes.HasPrefix(head, []byte("\ufeff")) {
			_, _ = reader.Discard(3)
			start = 3
		}
	}
	startIndex := math.Max(0, in.Offset-1)
	for line := 1; float64(line) <= math.Trunc(startIndex); {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		part, err := reader.ReadSlice('\n')
		start += int64(len(part))
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err == io.EOF {
			return Result{}, fmt.Errorf("offset %g is beyond end of file (%d lines total)", in.Offset, line)
		}
		if err != nil {
			return Result{}, err
		}
		line++
	}
	size := max(utf8.UTFMax, core.ToolLimitsFrom(ctx).OutputBytes)
	data, err := io.ReadAll(io.LimitReader(reader, int64(size)+1))
	if err != nil {
		return Result{}, err
	}
	if len(data) == 0 && in.ByteOffset > 0 {
		return Result{}, errors.New("byte_offset is beyond the file")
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
				return Result{}, err
			}
			_, err := reader.ReadSlice('\n')
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				return Result{}, err
			}
			total++
		}
		if math.Trunc(startIndex)+selected < 0 {
			selected += float64(total + lineStart - 1)
		}
	}
	if selected <= 0 {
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
		return Result{}, errors.New("file is binary or the offset splits a UTF-8 character. Use document tools for office files")
	}
	return readText(string(data[:end]), note), ctx.Err()
}

func readText(body, note string) Result {
	result := TextResult(body)
	result.ScriptValue = body
	result.ScriptDiagnostic = note
	if note != "" {
		result.Content += "\n" + note
	}
	return result
}

var screenshotTime = regexp.MustCompile(`(?i) (am|pm)\.`)
var unicodeSpaces = regexp.MustCompile("[\u00a0\u2000-\u200a\u202f\u205f\u3000]")

// Only read and edit look up alternative macOS and Unicode spellings. Writes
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
