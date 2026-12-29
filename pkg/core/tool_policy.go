package core

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"

	"clara/pkg/model/schema"
)

// ToolAuthorizer can deny a validated call before it reaches the tool.
type ToolAuthorizer func(context.Context, ToolInfo, ToolCall) error

func filterAgentTools(registered []AgentTool, active []string, disabled bool) []AgentTool {
	if disabled {
		return nil
	}
	tools := make([]AgentTool, 0, len(registered))
	seen := make(map[string]bool, len(registered))
	for _, tool := range registered {
		if tool == nil {
			continue
		}
		name := tool.Info().Name
		if name != "" && !seen[name] && (active == nil || slices.Contains(active, name)) {
			tools = append(tools, tool)
			seen[name] = true
		}
	}
	slices.SortFunc(tools, func(a, b AgentTool) int { return cmp.Compare(a.Info().Name, b.Info().Name) })
	return tools
}

func cloneFields(input map[string]any) map[string]any {
	if input == nil {
		return nil
	}
	out := make(map[string]any, len(input))
	for key, value := range input {
		out[key] = cloneField(value)
	}
	return out
}

func cloneField(value any) any {
	switch v := value.(type) {
	case map[string]any:
		return cloneFields(v)
	case map[string]string:
		return maps.Clone(v)
	case json.RawMessage:
		return slices.Clone(v)
	case []string:
		return slices.Clone(v)
	case []any:
		items := slices.Clone(v)
		for i, item := range items {
			items[i] = cloneField(item)
		}
		return items
	default:
		return v
	}
}

func toolDefinition(t AgentTool) ToolInfo {
	info := t.Info()
	input := info.InputSchema
	if input == nil {
		input = map[string]any{"type": "object", "properties": info.Parameters, "required": info.Required}
	}
	input = cloneFields(input)
	schema.Normalize(input)
	return ToolInfo{Name: info.Name, Description: info.Description, InputSchema: input, OutputSchema: info.OutputSchema}
}
