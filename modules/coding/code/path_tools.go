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
		case "read", "view", "write", "edit":
		default:
			out = append(out, tool)
			continue
		}
		copy := info
		copy.Parameters = maps.Clone(info.Parameters)
		copy.InputSchema = maps.Clone(info.InputSchema)
		copy.Description += " Host paths may be absolute, relative to the working directory or prefixed with ~/."
		if property, ok := copy.Parameters["path"].(map[string]any); ok {
			property = maps.Clone(property)
			copy.Parameters["path"] = property
			description, _ := property["description"].(string)
			property["description"] = "Real host path. " + description
		}
		if copy.InputSchema != nil {
			copy.InputSchema["properties"] = copy.Parameters
		}
		out = append(out, pathTool{AgentTool: tool, info: copy})
	}
	return out
}
