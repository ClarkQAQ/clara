package coding

import (
	"maps"

	"clara/pkg/model"
)

type pathTool struct {
	model.AgentTool
	info model.ToolInfo
}

func (t pathTool) Info() model.ToolInfo {
	return t.info
}

func hostPathTools(items []model.AgentTool) []model.AgentTool {
	out := make([]model.AgentTool, 0, len(items))
	for _, tool := range items {
		info := tool.Info()
		switch info.Name {
		case "list", "stat", "fs_instructions", "read", "write", "edit", "remove", "move", "copy", "glob", "grep":
		default:
			out = append(out, tool)
			continue
		}
		copy := info
		copy.Parameters = maps.Clone(info.Parameters)
		copy.InputSchema = maps.Clone(info.InputSchema)
		copy.Description = "Use real host paths: absolute paths are native, relative paths start at the current working directory, ~/ starts at home. " + info.Description
		for _, name := range []string{"path", "from", "to"} {
			if property, ok := copy.Parameters[name].(map[string]any); ok {
				property = maps.Clone(property)
				copy.Parameters[name] = property
				property["description"] = "Real host path. Absolute paths, ../ and ~/ are allowed; relative paths start at the current working directory."
				if name == "path" {
					required := false
					for _, field := range info.Required {
						required = required || field == name
					}
					if !required {
						property["description"] = property["description"].(string) + " Omitted path means the current working directory."
					}
				}
			}
		}
		if copy.Name == "glob" {
			if pattern, ok := copy.Parameters["pattern"].(map[string]any); ok {
				pattern = maps.Clone(pattern)
				copy.Parameters["pattern"] = pattern
				pattern["description"] = "Glob filter: *.go matches filenames recursively; **/*.go includes root files; patterns starting / match real absolute paths, relative patterns with / start at the search root."
			}
		}
		if copy.InputSchema != nil {
			copy.InputSchema["properties"] = copy.Parameters
		}
		out = append(out, pathTool{AgentTool: tool, info: copy})
	}
	return out
}
