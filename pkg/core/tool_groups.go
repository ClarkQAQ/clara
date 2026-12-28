package core

import (
	"context"
	"maps"
	"strings"
)

type groupKey struct{}

// RequestToolGroups returns the choices captured when the model received its tools.
func RequestToolGroups(ctx context.Context) ToolGroups {
	groups, _ := ctx.Value(groupKey{}).(ToolGroups)
	return groups
}

// ToolGroups contains explicit choices only. Missing groups are enabled.
// A nil overlay inherits every choice, including the default for new groups.
type ToolGroups map[string]bool

func (g ToolGroups) Enabled(group string) bool {
	enabled, found := g[group]
	return !found || enabled
}

func (g ToolGroups) With(overrides ToolGroups) ToolGroups {
	out := make(ToolGroups, len(g)+len(overrides))
	maps.Copy(out, g)
	maps.Copy(out, overrides)
	return out
}

// ToolGroup identifies a capability independent of the host's script spelling.
// Internal result channels are not user-selectable capabilities.
func ToolGroup(name string) string {
	if rest, ok := strings.CutPrefix(name, "clara__"); ok {
		if group, _, found := strings.Cut(rest, "__"); found {
			switch group {
			case "subagent", "terminal", "agent_to_agent", "project", "instructions", "session", "review":
				return group
			}
		}
	}
	switch {
	case strings.HasPrefix(name, "mcp__"), name == "mcp_search":
		return "mcp"
	case strings.HasPrefix(name, "calendar_"):
		return "calendar"
	}
	switch name {
	case "codemode":
		return "codemode"
	case "read", "edit", "write", "bash", "glob", "grep", "list", "stat", "move", "remove", "copy", "mkdir", "set_meta", "pwd", "read_output":
		return "coding"
	case "message_search", "message_read", "conversation_search", "fold_context", "compress_context", "handoff":
		return "context"
	case "document_create", "document_read", "document_ocr", "pdf_read", "pdf_info", "pdf_page":
		return "document"
	case "fs_instructions":
		return "instructions"
	case "list_models":
		return "model"
	case "request_user_input", "request_user_input_async":
		return "questions"
	case "read_skill", "read_skill_resource":
		return "skills"
	case "review_changes":
		return "review"
	case "spawn_agent", "send_message", "followup_task", "wait_agent", "list_agents", "close_agent", "interrupt_agent", "subagent_task", "list_acp_sessions":
		return "subagent"
	case "manage_conversations":
		return "session"
	case "get_plan", "update_plan", "get_goal", "update_goal":
		return "plan"
	case "search":
		return "knowledge"
	case "web_search", "web_fetch":
		return "web"
	case "message_send", "message_react", "file_send", "channel_list", "inbox_read", "face_expression", "skip_reply", "manage_tick_subscriptions":
		return "messages"
	case "speech_generate", "speech_recognize", "image_view":
		return "media"
	case "list_trash", "restore_trash":
		return "trash"
	case "sleep":
		return "runtime"
	case "reply", "report_verification", "report_tick":
		return ""
	default:
		return "custom"
	}
}

func (g ToolGroups) Allows(name string) bool {
	group := ToolGroup(name)
	return group == "" || g.Enabled(group) && (g.Enabled("codemode") || ScriptNamespace(name) == "" || name == "handoff")
}

// Filter retains the role's own tools only. A script-only tool never becomes
// a direct provider tool when code mode is switched off.
func (g ToolGroups) Filter(items []AgentTool) []AgentTool {
	out := make([]AgentTool, 0, len(items))
	for _, item := range items {
		if item != nil && g.Allows(item.Info().Name) {
			out = append(out, item)
		}
	}
	return out
}

// Restrict applies a narrower runtime grant without widening an explicit denial.
func (g ToolGroups) Restrict(other ToolGroups) ToolGroups {
	if len(other) == 0 {
		return g
	}
	out := g.With(nil)
	for group, on := range other {
		out[group] = g.Enabled(group) && on
	}
	return out
}

func directTools(items []AgentTool, disableHandoff bool) []AgentTool {
	var tools []AgentTool
	for _, item := range items {
		if ScriptNamespace(item.Info().Name) == "" {
			tools = append(tools, item)
		}
	}
	if !disableHandoff && CodeModeAvailable(tools) {
		tools = append(tools, handoffTool())
	}
	return filterAgentTools(tools, nil, false)
}
