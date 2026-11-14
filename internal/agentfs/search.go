package agentfs

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"clara-code/pkg/model"
	"clara-code/pkg/tool"
)

type fileTools struct {
	*tool.Files
	storage Files
}

func (f *fileTools) All() []tool.Tool {
	items := f.Files.All()
	for i, item := range items {
		switch item.Info().Name {
		case "edit":
			items[i] = f.scopeEdit(item)
		case "glob", "grep":
			items[i] = f.scopeSearch(item)
		}
	}
	return items
}

func (f *fileTools) Glob() tool.Tool { return f.scopeSearch(f.Files.Glob()) }
func (f *fileTools) Grep() tool.Tool { return f.scopeSearch(f.Files.Grep()) }

func (f *fileTools) scopeSearch(item tool.Tool) tool.Tool {
	if name := item.Info().Name; name == "glob" || name == "grep" {
		return workspaceSearch{Tool: item, storage: f.storage, glob: name == "glob"}
	}
	return item
}

type workspaceSearch struct {
	tool.Tool
	storage Files
	glob    bool
}

func (s workspaceSearch) Run(ctx context.Context, call model.ToolCall) (tool.Result, error) {
	var input map[string]json.RawMessage
	if json.Unmarshal([]byte(call.Input), &input) != nil {
		return s.Tool.Run(ctx, call)
	}
	var patterns []string
	if s.glob {
		var pattern string
		if json.Unmarshal(input["pattern"], &pattern) != nil {
			return s.Tool.Run(ctx, call)
		}
		patterns = []string{pattern}
	} else if json.Unmarshal(input["include"], &patterns) != nil {
		return s.Tool.Run(ctx, call)
	}
	if !slices.ContainsFunc(patterns, absoluteSearchPattern) {
		return s.Tool.Run(ctx, call)
	}
	var directory string
	if raw, ok := input["path"]; ok && json.Unmarshal(raw, &directory) != nil {
		return s.Tool.Run(ctx, call)
	}
	canonical, err := s.storage.ResolvePath(directory)
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	root, err := s.storage.workspaceRoot(canonical)
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	for i, pattern := range patterns {
		if !absoluteSearchPattern(pattern) {
			continue
		}
		prefix := strings.TrimSuffix(root.String(), "/")
		if prefix != "" && strings.HasPrefix(pattern, prefix+"/") {
			continue
		}
		if root == "/" || root.String() == localNamespace {
			patterns[i] = s.storage.accountPath(virtualPath(s.storage.LocalRoot, pattern)).String()
		} else {
			patterns[i] = prefix + pattern
		}
	}
	if s.glob {
		input["pattern"], _ = json.Marshal(patterns[0])
	} else {
		input["include"], _ = json.Marshal(patterns)
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return tool.Result{}, err
	}
	call.Input = string(raw)
	return s.Tool.Run(ctx, call)
}

func absoluteSearchPattern(value string) bool { return strings.HasPrefix(value, "/") }
