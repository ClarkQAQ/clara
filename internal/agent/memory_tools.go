package agent

import (
	"context"
	"fmt"
	"html"
	"path"
	"strings"

	"clara-cloud/internal/agent/prompts"
	"clara-cloud/internal/agentfs"
	"clara-cloud/internal/blob"
	"clara-code/pkg/tool"
)

type memoryIndexInput struct {
	Directory string `json:"directory,omitempty" description:"Directory under /mnt/index. Defaults to the root."`
	Cursor    string `json:"cursor,omitempty" description:"Value of nextCursor from the previous page."`
}

type memorySearchInput struct {
	Directory string `json:"directory,omitempty" description:"Directory under /mnt/index. Defaults to the root."`
	Cursor    string `json:"cursor,omitempty" description:"Value of nextCursor from the previous page."`
	Query     string `json:"query" description:"Keyword or phrase to find in titles, metadata, paths, or Markdown text."`
}

var (
	memoryIndexDescription  = prompts.MustRender("memory-index-tool", nil)
	memorySearchDescription = prompts.MustRender("memory-search-tool", nil)
)

func (s *Service) memoryTools(account string) []tool.Tool {
	return []tool.Tool{
		tool.Func(tool.Definition{Name: "memory_index", Description: memoryIndexDescription, Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true},
			func(ctx context.Context, in memoryIndexInput) (tool.Result, error) {
				page, err := s.findMemory(ctx, account, in, "")
				if err != nil {
					return tool.Result{}, err
				}
				return resultJSON(struct {
					Markdown   string `json:"markdown"`
					NextCursor string `json:"nextCursor"`
				}{renderMemoryIndex(page.Files), page.NextCursor})
			}),
		tool.Func(tool.Definition{Name: "memory_search", Description: memorySearchDescription, Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true},
			func(ctx context.Context, in memorySearchInput) (tool.Result, error) {
				if strings.TrimSpace(in.Query) == "" {
					return tool.ErrorResult("请输入要搜索的关键词"), nil
				}
				page, err := s.findMemory(ctx, account, memoryIndexInput{Directory: in.Directory, Cursor: in.Cursor}, in.Query)
				if err != nil {
					return tool.Result{}, err
				}
				return resultJSON(page)
			}),
	}
}

func memorySearchDirectory(directory string) (string, error) {
	if directory == "" || directory == "/" {
		return "/", nil
	}
	if !strings.HasPrefix(directory, "/") && !strings.Contains(directory, "://") {
		clean, err := blob.Clean("/" + directory)
		return clean, err
	}
	target, err := agentfs.Resolve(directory, "")
	if err != nil || target.Scheme != "local" {
		return "", ErrInvalid
	}
	if target.Path == agentfs.IndexRoot {
		return "/", nil
	}
	if tail, ok := strings.CutPrefix(target.Path, agentfs.IndexRoot+"/"); ok {
		return "/" + tail, nil
	}
	return "", ErrInvalid
}

func (s *Service) findMemory(ctx context.Context, account string, in memoryIndexInput, term string) (blob.IndexPage, error) {
	root, err := memorySearchDirectory(in.Directory)
	if err != nil {
		return blob.IndexPage{}, fmt.Errorf("请选择 /mnt/index 下的目录: %w", err)
	}
	page, err := s.Blobs.Scope(blob.Index).SearchIndex(ctx, account, root, term, in.Cursor)
	if err != nil {
		return blob.IndexPage{}, err
	}
	for i := range page.Files {
		page.Files[i].Path = (agentfs.Target{Scheme: "local", Path: path.Join(agentfs.IndexRoot, page.Files[i].Path)}).String()
	}
	return page, nil
}

func renderMemoryIndex(files []blob.IndexDocument) string {
	var out strings.Builder
	for _, file := range files {
		name := file.Name
		if file.Directory {
			name += "/"
		}
		fmt.Fprintf(&out, "- [%s](<%s>)", memoryMarkdownText(name), file.Path)
		if file.Description != "" {
			fmt.Fprintf(&out, " — %s", memoryMarkdownText(file.Description))
		}
		if len(file.Tags) > 0 {
			fmt.Fprintf(&out, " (%s)", memoryMarkdownText(strings.Join(file.Tags, ", ")))
		}
		out.WriteByte('\n')
	}
	return out.String()
}

var escapeMemoryMarkdown = strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]", "*", "\\*", "_", "\\_", "`", "\\`", "~", "\\~", "!", "\\!")

func memoryMarkdownText(text string) string {
	return escapeMemoryMarkdown.Replace(html.EscapeString(strings.Join(strings.Fields(text), " ")))
}
