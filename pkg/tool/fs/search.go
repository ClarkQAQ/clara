package fs

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"clara/pkg/util/errs"
)

// SearchDiagnostics distinguishes complete searches from partial results.
type SearchDiagnostics struct {
	Truncated bool
	Skipped   int
	Warnings  []string
}

func (d *SearchDiagnostics) warn(message string) {
	d.Truncated = true
	d.Warnings = append(d.Warnings, message)
}

// GlobOptions controls file discovery. Walk bounds traversal independently of results.
type GlobOptions struct {
	Pattern    string
	Offset     int
	MaxResults int
	Walk       WalkOptions
}

type GlobResult struct {
	Entries []Entry
	SearchDiagnostics
}

type SearchResult struct {
	Hits []SearchHit
	SearchDiagnostics
}

type filePattern struct {
	parts              []string
	volume             string
	absolute, basename bool
}

func compilePattern(pattern string) (filePattern, error) {
	if pattern == "" || len(pattern) > 4096 || strings.IndexByte(pattern, 0) >= 0 {
		return filePattern{}, errs.New(errs.CodeInvalidArgument, "glob pattern must contain 1 to 4096 bytes")
	}
	volume := ""
	if !strings.Contains(pattern, `\`) && filepath.IsAbs(pattern) {
		volume = filepath.ToSlash(filepath.VolumeName(pattern))
		pattern = strings.TrimPrefix(pattern, volume)
	}
	p := filePattern{volume: volume, absolute: strings.HasPrefix(pattern, "/"), basename: !strings.Contains(pattern, "/")}
	p.parts = strings.Split(strings.TrimPrefix(pattern, "/"), "/")
	if len(p.parts) > 64 {
		return filePattern{}, errs.New(errs.CodeInvalidArgument, "glob pattern has more than 64 components")
	}
	for _, part := range p.parts {
		if part == "" || part == "." || part == ".." {
			return filePattern{}, errs.New(errs.CodeInvalidArgument, "glob pattern contains an empty, . or .. component")
		}
		if _, err := path.Match(part, ""); err != nil {
			return filePattern{}, errs.Wrap(errs.CodeInvalidArgument, "invalid glob pattern "+pattern, err)
		}
	}
	return p, nil
}

func (p filePattern) matches(root Path, entry Entry) bool {
	value := entry.Path.String()
	if p.absolute {
		volume := filepath.ToSlash(filepath.VolumeName(value))
		if p.volume != "" && !strings.EqualFold(p.volume, volume) {
			return false
		}
		value = strings.TrimPrefix(value, volume)
	}
	value = strings.TrimPrefix(value, "/")
	if p.basename {
		value = entry.Name
	} else if !p.absolute && root != "/" {
		value = strings.TrimPrefix(entry.Path.String(), strings.TrimRight(root.String(), "/")+"/")
		if entry.Path == root {
			value = entry.Name
		}
	}
	names := strings.Split(value, "/")
	// Dynamic programming keeps repeated ** components bounded.
	previous := make([]bool, len(names)+1)
	previous[0] = true
	for _, part := range p.parts {
		current := make([]bool, len(names)+1)
		if part == "**" {
			current[0] = previous[0]
			for j := 1; j <= len(names); j++ {
				current[j] = previous[j] || current[j-1]
			}
		} else {
			for j, name := range names {
				matched, _ := path.Match(part, name)
				current[j+1] = previous[j] && matched
			}
		}
		previous = current
	}
	return previous[len(names)]
}

func (s *Service) searchFiles(ctx context.Context, root Path, options WalkOptions) ([]Entry, SearchDiagnostics, error) {
	var diagnostic SearchDiagnostics
	entry, err := s.FS.Stat(ctx, root)
	if err != nil {
		return nil, diagnostic, err
	}
	queue := []WalkEntry{{Entry: entry}}
	var files []Entry
	visited := 0
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, diagnostic, err
		}
		item := queue[0]
		queue = queue[1:]
		visited++
		if item.IsLink || (!item.IsDir && !item.Mode.IsRegular()) {
			diagnostic.Skipped++
			continue
		}
		if !item.IsDir {
			files = append(files, item.Entry)
			continue
		}
		if options.MaxDepth > 0 && item.Depth >= options.MaxDepth {
			diagnostic.warn("depth limit reached at " + item.Path.String())
			continue
		}
		children, err := s.FS.ReadDir(ctx, item.Path)
		if err != nil {
			if ctx.Err() != nil {
				return nil, diagnostic, ctx.Err()
			}
			if item.Path == root {
				return nil, diagnostic, err
			}
			diagnostic.warn(item.Path.String() + ": " + err.Error())
			continue
		}
		sort.SliceStable(children, func(i, j int) bool { return children[i].Name < children[j].Name })
		for _, child := range children {
			if options.MaxEntries > 0 && visited+len(queue) >= options.MaxEntries {
				diagnostic.warn("traversal entry limit reached")
				break
			}
			queue = append(queue, WalkEntry{Entry: child, Depth: item.Depth + 1})
		}
	}
	return files, diagnostic, nil
}

// GlobDetailed finds ordinary files and reports incomplete traversal.
func (s *Service) GlobDetailed(ctx context.Context, root Path, options GlobOptions) (GlobResult, error) {
	var result GlobResult
	pattern, err := compilePattern(options.Pattern)
	if err != nil {
		return result, err
	}
	root, err = ResolvePath(s.FS, root.String())
	if err != nil {
		return result, err
	}
	limit := options.MaxResults
	if limit <= 0 {
		limit = 500
	}
	skip := options.Offset
	files, diagnostic, err := s.searchFiles(ctx, root, options.Walk)
	result.SearchDiagnostics = diagnostic
	if err != nil {
		return result, err
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if pattern.matches(root, file) {
			if skip > 0 {
				skip--
				continue
			}
			if len(result.Entries) == limit {
				result.warn(fmt.Sprintf("match limit reached. Continue with offset=%d", options.Offset+len(result.Entries)))
				break
			}
			result.Entries = append(result.Entries, file)
		}
	}
	return result, nil
}

// GrepDetailed searches literal text and reports skipped or incomplete reads.
func (s *Service) GrepDetailed(ctx context.Context, root Path, options SearchOptions) (SearchResult, error) {
	var result SearchResult
	if options.Query == "" {
		return result, errs.New(errs.CodeInvalidArgument, "query must not be empty")
	}
	var patterns []filePattern
	for _, raw := range options.Include {
		pattern, err := compilePattern(raw)
		if err != nil {
			return result, err
		}
		patterns = append(patterns, pattern)
	}
	root, err := ResolvePath(s.FS, root.String())
	if err != nil {
		return result, err
	}
	if options.MaxResults <= 0 {
		options.MaxResults = 200
	}
	skip := options.Offset
	files, diagnostic, err := s.searchFiles(ctx, root, options.Walk)
	result.SearchDiagnostics = diagnostic
	if err != nil {
		return result, err
	}
	needle := options.Query
	if !options.MatchCase {
		needle = strings.ToLower(needle)
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		included := len(patterns) == 0
		for _, pattern := range patterns {
			included = included || pattern.matches(root, file)
		}
		if !included {
			continue
		}
		if options.MaxFileSize > 0 && file.Size > options.MaxFileSize {
			result.Skipped++
			result.warn(file.Path.String() + ": file size limit reached")
			continue
		}
		reader, err := s.FS.Open(ctx, file.Path)
		if err == nil {
			var more bool
			more, err = searchLines(ctx, reader, file.Path, needle, options, &skip, &result)
			_ = reader.Close()
			if more {
				result.warn(fmt.Sprintf("hit limit reached. Continue with offset=%d", options.Offset+len(result.Hits)))
				return result, nil
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			result.Skipped++
			result.warn(file.Path.String() + ": " + err.Error())
		}
	}
	return result, nil
}

// searchLines reads across buffer boundaries, including a match in a line
// longer than a scanner token. The host pages the original matching line.
func searchLines(ctx context.Context, source io.Reader, path Path, needle string, options SearchOptions, skip *int, result *SearchResult) (bool, error) {
	reader := bufio.NewReader(source)
	var size int64
	for line := 1; ; line++ {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		text, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return false, err
		}
		size += int64(len(text))
		if options.MaxFileSize > 0 && size > options.MaxFileSize {
			return false, fmt.Errorf("file grew beyond the size limit")
		}
		if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
			result.Skipped++
			return false, nil
		}
		text = strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
		haystack := text
		if !options.MatchCase {
			haystack = strings.ToLower(text)
		}
		if strings.Contains(haystack, needle) {
			switch {
			case *skip > 0:
				*skip--
			case len(result.Hits) == options.MaxResults:
				return true, nil
			default:
				result.Hits = append(result.Hits, SearchHit{Path: path, Line: line, Text: text})
			}
		}
		if err == io.EOF {
			return false, nil
		}
	}
}
