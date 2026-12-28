package agentfs

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"

	"clara/pkg/model"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
)

type fileTools struct {
	*tool.Files
	storage Files
}

func (f *fileTools) All() []tool.Tool {
	// Cloud provides its own view tool with model-specific image lifetimes.
	items := slices.DeleteFunc(f.Files.All(), func(item tool.Tool) bool { return item.Info().Name == "view" })
	for i, item := range items {
		switch item.Info().Name {
		case "stat":
			items[i] = f.stat()
		case "edit", "write":
			items[i] = f.scopeEdit(item)
		case "glob", "grep":
			items[i] = f.scopeSearch(item)
		}
		items[i] = f.describePaths(items[i])
	}
	return append(items, f.Mkdir(), f.SetMeta(), f.Search())
}

func (f *fileTools) Write() tool.Tool        { return f.describePaths(f.scopeEdit(f.Files.Write())) }
func (f *fileTools) Copy() tool.Tool         { return f.describePaths(f.Files.Copy()) }
func (f *fileTools) Read() tool.Tool         { return f.describePaths(f.Files.Read()) }
func (f *fileTools) List() tool.Tool         { return f.describePaths(f.Files.List()) }
func (f *fileTools) Stat() tool.Tool         { return f.describePaths(f.stat()) }
func (f *fileTools) Instructions() tool.Tool { return f.describePaths(f.Files.Instructions()) }
func (f *fileTools) Glob() tool.Tool         { return f.describePaths(f.scopeSearch(f.Files.Glob())) }
func (f *fileTools) Grep() tool.Tool         { return f.describePaths(f.scopeSearch(f.Files.Grep())) }

type workspacePaths struct {
	tool.Tool
	description string
}

func (f *fileTools) describePaths(item tool.Tool) tool.Tool {
	var paths []string
	if f.storage.namespace().hasAccountMounts() && !f.storage.HideMemory {
		paths = append(paths, "local://"+MemoryPath)
	}
	if f.storage.ProjectID != "" {
		paths = append(paths, (Target{Scheme: "local", Path: ProjectPath(f.storage.LocalRoot) + InstructionsPath}).String())
	}
	if len(paths) == 0 {
		return item
	}
	return workspacePaths{Tool: item, description: "Additional account paths: " + strings.Join(paths, ", ") + "."}
}

func (p workspacePaths) Info() model.ToolInfo {
	info := p.Tool.Info()
	var updated map[string]any
	for _, field := range []string{"path", "from", "to"} {
		property, ok := info.Parameters[field].(map[string]any)
		if !ok {
			continue
		}
		if updated == nil {
			updated = maps.Clone(info.Parameters)
		}
		property = maps.Clone(property)
		description, _ := property["description"].(string)
		property["description"] = strings.TrimSpace(description + " " + p.description)
		updated[field] = property
	}
	if updated != nil {
		info.Parameters = updated
		if info.InputSchema != nil {
			info.InputSchema = maps.Clone(info.InputSchema)
			info.InputSchema["properties"] = updated
		}
	}
	return info
}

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

type searchSessionKey struct{}

// A recursive search owns one SFTP session across Stat, ReadDir and Open.
type searchSession struct {
	once           sync.Once
	account, alias string
	files          corefs.FS
	disconnect     func() error
	err            error
}

func (s workspaceSearch) Run(ctx context.Context, call model.ToolCall) (tool.Result, error) {
	var session searchSession
	ctx = context.WithValue(ctx, searchSessionKey{}, &session)
	defer func() {
		if session.disconnect != nil {
			_ = session.disconnect()
		}
	}()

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
			patterns[i] = s.storage.accountPath(pattern).String()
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
