package core

import "strings"

// ToolGroup identifies a capability independent of the host's script spelling.
// Internal result channels have no discovery group.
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
