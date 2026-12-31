package agentfs

import (
	"context"
	"maps"
	"strings"

	"clara/internal/selected/storage/cloud/agentfs/remote"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/files"
)

type fileTools struct {
	*files.Files
	storage Files
}

// RunOperation reports validation failures under the published operation name.
// Only the wrapper selects this name. Keep file contents and diagnostics intact.
func RunOperation(ctx context.Context, item tool.Tool, name string, call model.ToolCall) (tool.Result, error) {
	call.Name = item.Info().Name
	result, err := item.Run(ctx, call)
	if result.IsError {
		if detail, ok := strings.CutPrefix(result.Content, call.Name+": "); ok {
			result.Content = name + ": " + detail
		}
	}
	return result, err
}

func (f *fileTools) All() []tool.Tool {
	return []tool.Tool{f.Read(), f.Write(), f.describePaths(f.scopeEdit(f.Files.Edit()))}
}

func (f *fileTools) Write() tool.Tool { return f.describePaths(f.scopeEdit(f.Files.Write())) }
func (f *fileTools) Move() tool.Tool  { return f.describePaths(f.Files.Move()) }
func (f *fileTools) Mkdir() tool.Tool { return f.describePaths(f.mkdir()) }
func (f *fileTools) Copy() tool.Tool  { return f.describePaths(f.Files.Copy()) }
func (f *fileTools) Read() tool.Tool  { return f.describePaths(f.Files.Read()) }
func (f *fileTools) List() tool.Tool  { return f.describePaths(f.Files.List()) }
func (f *fileTools) Stat() tool.Tool  { return f.describePaths(f.stat()) }
func (f *fileTools) Glob() tool.Tool  { return f.describePaths(f.scopeSearch(f.GlobListing())) }
func (f *fileTools) Grep() tool.Tool  { return f.describePaths(f.scopeSearch(f.Files.Grep())) }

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
		if f.storage.RemoteAllowed {
			return workspacePaths{Tool: item}
		}
		return item
	}
	return workspacePaths{Tool: item, description: "Additional account paths: " + strings.Join(paths, ", ") + "."}
}

func (p workspacePaths) Info() model.ToolInfo {
	info := p.Tool.Info()
	if p.description == "" {
		return info
	}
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

func (p workspacePaths) Run(ctx context.Context, call model.ToolCall) (tool.Result, error) {
	ctx, closeSession := remote.WithSession(ctx)
	defer closeSession()
	return p.Tool.Run(ctx, call)
}
