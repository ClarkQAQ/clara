package agent

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"maps"
	"reflect"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/pkg/model"
	"clara/pkg/tool"
	"github.com/google/jsonschema-go/jsonschema"
)

// These actions share the existing transaction and dispatch IDs. Expose only
// the fields the action accepts, independently of the session administration tool.
type managementAction struct {
	name, action, fields, required, description string
	output                                      json.RawMessage
}

// Management results include conversation rows without traversing the Ent relationship graph.
func conversationResultSchema[T any]() json.RawMessage {
	s, err := jsonschema.For[T](&jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[ent.ConversationEdges](): {Type: "object"},
		reflect.TypeFor[jsontext.Value]():        {},
		reflect.TypeFor[json.RawMessage]():       {},
		reflect.TypeFor[[]byte]():                {Types: []string{"string", "null"}},
	}})
	if err != nil {
		panic(err)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return raw
}

var (
	conversationSchema   = conversationResultSchema[ent.Conversation]()
	dispatchSchema       = tool.ResultSchema[DispatchReceipt]()
	projectChangeSchema  = tool.ResultSchema[managedProjectChange]()
	sidebarSchema        = tool.ResultSchema[ProjectSidebar]()
	instructionsSchema   = tool.ResultSchema[managedProjectInstructions]()
	administrationSchema = tool.UnionSchema(tool.TextSchema(), conversationSchema, conversationResultSchema[[]ent.Conversation](), dispatchSchema, tool.ResultSchema[Queue](), tool.ResultSchema[QueueChange]())
)

var managementActions = []managementAction{
	{"clara__agent_to_agent__send", "send", "id text reply_to attachments mode queue_action queue_version sources acceptance supersedes rework", "id", "Send text or attachments to an ordinary conversation. Queue by default. With mode=steer use queue_action=keep or clear and queue_version for paused work. A callback delivers the result.", dispatchSchema},
	{"clara__agent_to_agent__answer", "answer", "id turn_id question_sequence answers skipped_question_ids", "id turn_id question_sequence", "Answer synchronous questions with can_answer=true. Map question IDs to labels or text. List omitted IDs in skipped_question_ids.", tool.TextSchema()},
	{"clara__agent_to_agent__stop", "stop", "id turn_id", "id", "Stop work in the selected ordinary conversation.", tool.TextSchema()},
	{"clara__project__make", "create_project", "project sidebar_version", "project", "Create a project with its title and optional workspace folder_entry_id.", projectChangeSchema},
	{"clara__project__list", "list_projects", "", "", "List projects, workspace folders and sidebar version.", sidebarSchema},
	{"clara__project__configure", "update_project", "project_id project sidebar_version", "project_id project", "Change selected project settings.", projectChangeSchema},
	{"clara__project__remove", "delete_project", "project_id sidebar_version", "project_id", "Remove the project, keeping conversations and workspace files.", sidebarSchema},
	{"clara__project__move", "move", "id project_id conversation_ids sidebar_version", "id project_id", "Move a conversation to a project. An empty project_id unassigns it. A full conversation_ids ordering requires sidebar_version.", sidebarSchema},
	{"clara__project__reorder", "reorder_sidebar", "sidebar_version project_ids conversation_ids sort", "sidebar_version", "Apply a complete project or conversation ordering using the sidebar version.", sidebarSchema},
	{"clara__instructions__read", "get_project_instructions", "project_id", "project_id", "Read a project's AGENTS.md and revision.", instructionsSchema},
	{"clara__instructions__write", "set_project_instructions", "project_id instructions revision", "project_id instructions revision", "Save the complete project AGENTS.md with its current revision. Empty text clears it.", instructionsSchema},
	{"clara__review__list", "reviews", "", "", "List pending delegation reviews.", tool.ResultSchema[[]reviewNotice]()},
	{"clara__review__report", "report", "report_id", "report_id", "Read a delegation report, checks, attachments and receipts. Use read_output with output_ref for the answer.", tool.ResultSchema[reportDetails]()},
	{"clara__review__submit", "review", "review", "review", "Submit a verdict with evidence for every acceptance criterion.", tool.ResultSchema[reviewNotice]()},
	{"clara__session__make", "create", "title project_id model_alias reasoning_effort runtime_mode", "", "Create an ordinary conversation. A nonempty reasoning_effort requires model_alias.", conversationSchema},
	{"clara__session__config", "inspect", "id before", "id", "Inspect an ordinary conversation, including pending questions, plans and queue.", conversationResultSchema[managedConversation]()},
	{"clara__session__configure", "configure", "id model_alias reasoning_effort runtime_mode", "id", "Set at least one of model_alias, reasoning_effort or runtime_mode.", conversationSchema},
	{"clara__session__archive", "archive", "id", "id", "Archive an idle ordinary conversation.", conversationSchema},
}

func managementActionName(name string) string {
	for _, op := range managementActions {
		if name == op.name {
			return op.action
		}
	}
	return ""
}

func managementCatalog(base managementRunner) []tool.Tool {
	original := base.Info()
	admin := managementAction{
		name: original.Name, description: original.Description, output: administrationSchema,
		fields: "action id title text archived pinned enabled message_id queue_action queue_version project_id sort attachments sources acceptance supersedes rework", required: "action",
	}
	result := make([]tool.Tool, 0, len(managementActions)+1)
	for _, op := range append([]managementAction{admin}, managementActions...) {
		fields := make(map[string]any)
		for _, name := range strings.Fields(op.fields) {
			fields[name] = original.Parameters[name]
		}
		switch op.action {
		case "":
			fields["action"] = map[string]any{"type": "string", "enum": []string{"list", "rename", "pin", "restore", "delete", "plan_mode", "approve_plan", "revise_plan", "discard_plan", "resume_plan", "queue", "change_queue"}}
			fields["queue_action"] = map[string]any{"type": "string", "enum": []string{"resume", "steer", "remove", "keep", "clear"}}
		case "send":
			fields["queue_action"] = map[string]any{"type": "string", "enum": []string{"keep", "clear"}}
		case "create_project", "update_project":
			project := maps.Clone(fields["project"].(map[string]any))
			project["additionalProperties"] = false
			props := maps.Clone(project["properties"].(map[string]any))
			props["icon"] = map[string]any{"type": "string", "description": "Available icons: " + strings.Join(projectIcons, ", ")}
			project["properties"] = props
			if op.action == "create_project" {
				project["required"] = []string{"title"}
			}
			fields["project"] = project
		}
		input, err := json.Marshal(map[string]any{"type": "object", "properties": fields, "required": strings.Fields(op.required), "additionalProperties": false})
		if err != nil {
			panic(err)
		}
		effect := original.Effect
		if slices.Contains([]string{"list_projects", "get_project_instructions", "reviews", "report", "inspect"}, op.action) {
			effect = model.EffectRead
		}
		def := tool.Definition{Name: op.name, Description: op.description, InputSchema: input, OutputSchema: op.output, Effects: []tool.Effect{effect}}
		result = append(result, tool.FuncWithCall(def, func(ctx context.Context, in manageInput, call model.ToolCall) (tool.Result, error) {
			if op.action != "" {
				in.Action = op.action
			}
			return base.run(ctx, in, call)
		}))
	}
	return result
}
