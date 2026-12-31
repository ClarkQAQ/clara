// Package project exposes the Cloud sidebar tools independently of session management.
package project

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"strings"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/model/schema"
	"clara/pkg/tool"
)

type Patch struct {
	Title         *string `json:"title,omitempty"`
	Icon          *string `json:"icon,omitempty"`
	Color         *string `json:"color,omitempty" description:"Six-digit hex color; use an empty string to clear it."`
	FolderEntryID *string `json:"folder_entry_id,omitempty" description:"ID of a directory returned by clara__library__stat or clara__library__mkdir."`
	Pinned        *bool   `json:"pinned,omitempty"`
	Collapsed     *bool   `json:"collapsed,omitempty"`
}

type Input struct {
	ID              string   `json:"id,omitempty"`
	Project         *Patch   `json:"project,omitempty"`
	ProjectID       *string  `json:"project_id,omitempty"`
	SidebarVersion  *int64   `json:"sidebar_version,omitempty"`
	ProjectIDs      []string `json:"project_ids,omitempty"`
	ConversationIDs []string `json:"conversation_ids,omitempty"`
	Sort            string   `json:"sort,omitempty" enum:"manual,updated"`
}

var operations = []struct{ name, fields, required, description string }{
	{"make", "project sidebar_version", "project", "Create a project with a title and optional workspace folder_entry_id."},
	{"list", "", "", "List projects, workspace folders and sidebar version."},
	{"configure", "project_id project sidebar_version", "project_id project", "Change selected project settings."},
	{"remove", "project_id sidebar_version", "project_id", "Remove a project, keeping conversations and workspace files."},
	{"move", "id project_id conversation_ids sidebar_version", "id project_id", "Move a conversation to a project. An empty project_id unassigns it. A full conversation_ids ordering requires sidebar_version."},
	{"reorder", "sidebar_version project_ids conversation_ids sort", "sidebar_version", "Apply a complete project or conversation ordering using the sidebar version."},
}

func Tools(icons []string, sidebar, change json.RawMessage, run func(context.Context, string, Input, string) (tool.Result, error)) []tool.Tool {
	params := schema.ToParameters(schema.Generate(reflect.TypeFor[Input]()))
	result := make([]tool.Tool, 0, len(operations))
	for _, op := range operations {
		fields := map[string]any{}
		for _, k := range strings.Fields(op.fields) {
			fields[k] = params[k]
		}
		output := sidebar
		if op.name == "make" || op.name == "configure" {
			output = change
			project := maps.Clone(fields["project"].(map[string]any))
			project["additionalProperties"] = false
			props := maps.Clone(project["properties"].(map[string]any))
			props["icon"] = map[string]any{"type": "string", "description": "Available icons: " + strings.Join(icons, ", ")}
			project["properties"] = props
			if op.name == "make" {
				project["required"] = []string{"title"}
			}
			fields["project"] = project
		}
		schema := map[string]any{"type": "object", "properties": fields, "additionalProperties": false}
		if op.required != "" {
			schema["required"] = strings.Fields(op.required)
		}
		raw, err := json.Marshal(schema)
		if err != nil {
			panic(err)
		}
		effect := tool.EffectState
		switch op.name {
		case "list":
			effect = tool.EffectRead
		case "remove":
			effect = tool.EffectDelete
		}
		def := tool.Definition{Name: "clara__project__" + op.name, Description: op.description, InputSchema: raw, OutputSchema: output, Effects: []tool.Effect{effect}}
		result = append(result, tool.FuncWithCall(def, func(ctx context.Context, in Input, call model.ToolCall) (tool.Result, error) {
			return run(ctx, op.name, in, core.ScriptRequestID(ctx, call.ID))
		}))
	}
	return result
}
