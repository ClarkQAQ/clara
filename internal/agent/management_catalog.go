package agent

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
)

// These actions share the existing transaction and dispatch IDs. Expose only
// the fields the action accepts, independently of the session administration tool.
type managementAction struct {
	name, action, fields, required, description string
}

var managementActions = []managementAction{
	{"clara__agent_to_agent__send", "send", "id text reply_to attachments mode queue_action queue_version sources acceptance supersedes rework", "id", "Send text or attachments to an ordinary conversation. Queue by default or steer active work. A callback delivers the result."},
	{"clara__agent_to_agent__answer", "answer", "id turn_id question_sequence answers skipped_question_ids", "id turn_id question_sequence", "Answer pending synchronous questions the personal Agent is permitted to resolve."},
	{"clara__agent_to_agent__stop", "stop", "id turn_id", "id", "Stop work in the selected ordinary conversation."},
	{"clara__project__make", "create_project", "project sidebar_version", "project", "Create a project with its title and optional workspace folder_entry_id."},
	{"clara__project__list", "list_projects", "", "", "List projects, workspace folders and sidebar version."},
	{"clara__project__configure", "update_project", "project_id project sidebar_version", "project_id project", "Change selected project settings."},
	{"clara__project__remove", "delete_project", "project_id sidebar_version", "project_id", "Remove the project, keeping conversations and workspace files."},
	{"clara__project__move", "move", "id project_id conversation_ids sidebar_version", "id project_id", "Move a conversation to a project. An empty project_id unassigns it."},
	{"clara__project__reorder", "reorder_sidebar", "sidebar_version project_ids conversation_ids sort", "sidebar_version", "Apply a complete project or conversation ordering using the sidebar version."},
	{"clara__instructions__read", "get_project_instructions", "project_id", "project_id", "Read a project's AGENTS.md and revision."},
	{"clara__instructions__write", "set_project_instructions", "project_id instructions revision", "project_id instructions revision", "Save the complete project AGENTS.md with its current revision. Empty text clears it."},
	{"clara__review__list", "reviews", "", "", "List pending delegation reviews."},
	{"clara__review__report", "report", "report_id", "report_id", "Read a delegation report, checks, attachments and receipts."},
	{"clara__review__submit", "review", "review", "review", "Submit a verdict with evidence for every acceptance criterion."},
	{"clara__session__make", "create", "title project_id model_alias reasoning_effort runtime_mode", "", "Create an ordinary conversation, optionally inside a project."},
	{"clara__session__config", "inspect", "id before", "id", "Inspect an ordinary conversation, including pending questions, plans and queue."},
	{"clara__session__configure", "configure", "id model_alias reasoning_effort runtime_mode", "id", "Set the ordinary conversation's model and reasoning level."},
	{"clara__session__archive", "archive", "id", "id", "Archive an idle ordinary conversation."},
}

func managementActionName(name string) string {
	for _, op := range managementActions {
		if name == op.name {
			return op.action
		}
	}
	return ""
}

type managementBinding struct {
	tool.Tool
	info   model.ToolInfo
	action string
	groups core.ToolGroups
}

func (b managementBinding) Info() model.ToolInfo { return b.info }

func (b managementBinding) Run(ctx context.Context, call model.ToolCall) (tool.Result, error) {
	var in manageInput
	if json.Unmarshal([]byte(call.Input), &in) != nil {
		return tool.ErrorResult("Invalid conversation management parameters"), nil
	}
	if b.action != "" {
		in.Action = b.action
		raw, err := json.Marshal(in)
		if err != nil {
			return tool.Result{}, err
		}
		call.Input = string(raw)
	} else {
		for _, op := range managementActions {
			if in.Action == op.action && !b.groups.Allows(op.name) {
				return tool.ErrorResult("This action is disabled"), nil
			}
		}
	}
	return b.Tool.Run(ctx, call)
}

func managementCatalog(base tool.Tool, groups core.ToolGroups) []tool.Tool {
	var result []tool.Tool
	original := base.Info()
	if groups.Allows(original.Name) {
		info := original
		actions := []string{"list", "rename", "pin", "restore", "delete", "plan_mode", "approve_plan", "revise_plan", "discard_plan", "resume_plan", "queue", "change_queue"}
		info.Description = "Use this tool only for actions in its enum. Separate tools in the session, project, instructions, delegation and review namespaces implement the other operations described below.\n" + info.Description
		info.Parameters = maps.Clone(original.Parameters)
		info.Parameters["action"] = map[string]any{"type": "string", "enum": actions}
		info.InputSchema = maps.Clone(original.InputSchema)
		info.InputSchema["properties"] = info.Parameters
		if !groups.Enabled("project") || !groups.Enabled("review") || !groups.Enabled("instructions") || !groups.Enabled("agent_to_agent") {
			info.Description = "List ordinary conversations and manage titles, pinning, restoration, deletion, plans and queues. Use only the listed actions."
		}
		result = append(result, managementBinding{base, info, "", groups})
	}
	for _, op := range managementActions {
		if !groups.Allows(op.name) {
			continue
		}
		info := original
		info.Name, info.Description = op.name, op.description
		info.Parameters = make(map[string]any)
		for _, name := range strings.Fields(op.fields) {
			info.Parameters[name] = original.Parameters[name]
		}
		info.Required = strings.Fields(op.required)
		info.InputSchema = map[string]any{"type": "object", "properties": info.Parameters, "required": info.Required, "additionalProperties": false}
		if slices.Contains([]string{"list_projects", "get_project_instructions", "reviews", "report", "inspect"}, op.action) {
			info.Effect = model.EffectRead
		}
		result = append(result, managementBinding{base, info, op.action, groups})
	}
	return result
}
