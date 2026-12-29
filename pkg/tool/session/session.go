// Package session binds shared session operations to a host service.
package session

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/model/schema"
	"clara/pkg/tool"
)

// Input uses one schema vocabulary for Cloud and local sessions.
// Only the parameters of the requested operation are exposed to the model.
type Input struct {
	ID                 string            `json:"id,omitempty" description:"Target session ID from list or make."`
	Title              string            `json:"title,omitempty"`
	Query              string            `json:"query,omitempty" description:"Search titles, message text and attachment names."`
	Cursor             string            `json:"cursor,omitempty" description:"next_cursor from the previous page."`
	Limit              int               `json:"limit,omitempty" description:"Number of items per page."`
	Archived           *bool             `json:"archived,omitempty" description:"Filter on list. On archive, true archives and false restores."`
	ProjectID          *string           `json:"project_id,omitempty" description:"Cloud project ID or local project directory."`
	Sort               string            `json:"sort,omitempty" enum:"manual,updated"`
	Cwd                *string           `json:"cwd,omitempty" description:"Working directory path or Cloud workspace URI."`
	ModelAlias         *string           `json:"model_alias,omitempty"`
	Effort             *string           `json:"reasoning_effort,omitempty"`
	RuntimeMode        *string           `json:"runtime_mode,omitempty" enum:"standard,swarm,persistent"`
	PlanMode           *bool             `json:"plan_mode,omitempty"`
	Pinned             *bool             `json:"pinned,omitempty"`
	Before             int64             `json:"before,omitempty" description:"Use next_before to fetch older records."`
	Text               string            `json:"text,omitempty"`
	Attachments        []string          `json:"attachments,omitempty" description:"File paths in the sending workspace."`
	ReplyTo            string            `json:"reply_to,omitempty" description:"Message or turn ID to reply to."`
	Mode               string            `json:"mode,omitempty" enum:"queue,steer" description:"Queue a follow-up (default) or steer the current turn."`
	QueueAction        string            `json:"queue_action,omitempty" description:"queue: resume, steer, remove. send: keep or clear paused inputs with mode=steer."`
	QueueVersion       int64             `json:"queue_version,omitempty" description:"Current queue version when modifying queued messages."`
	MessageID          string            `json:"message_id,omitempty" description:"Plan message ID for plan decisions or queued message ID for queue operations."`
	PlanAction         string            `json:"plan_action,omitempty" enum:"approve,revise,discard,resume" description:"Use with message_id. Include feedback in text for revise."`
	TurnID             string            `json:"turn_id,omitempty" description:"Target turn, or local question batch ID for user_input."`
	QuestionSequence   int64             `json:"question_sequence,omitempty" description:"Cloud pending question sequence from config."`
	UserInput          map[string]string `json:"user_input,omitempty" description:"Answers by question ID for a pending synchronous or asynchronous question."`
	SkippedQuestionIDs []string          `json:"skipped_question_ids,omitempty"`
}

type Handler func(context.Context, string, Input, string) (any, error)

type Role uint8

const (
	Code Role = iota
	Ordinary
	Personal
)

func (role Role) allows(op, field string) bool {
	switch op {
	case "list":
		return role != Code || field != "sort"
	case "config":
		return field != "before" || role == Personal
	case "configure":
		switch field {
		case "pinned":
			return role == Personal
		case "title", "runtime_mode", "plan_mode":
			return role != Ordinary
		}
	case "send":
		switch field {
		case "queue_action", "queue_version":
			return role == Personal
		case "question_sequence":
			return role != Code
		}
	}
	return true
}

var sessionOperations = []struct {
	name, fields, required, description string
	read                                bool
}{
	{"list", "query cursor limit archived project_id sort", "", "List other saved sessions, including archived ones. Search by title, message or attachment. Use the returned ID, can_send, can_reply and actions.", true},
	{"make", "title project_id cwd model_alias reasoning_effort runtime_mode", "", "Create an ordinary session. Return its ID and configuration.", false},
	{"config", "id before", "id", "Read model, reasoning effort, working directory and pending questions or plans. The Cloud personal agent can inspect messages and the queue.", true},
	{"configure", "id title pinned model_alias reasoning_effort runtime_mode plan_mode cwd", "id", "Update selected session settings. Omitted fields stay unchanged.", false},
	{"send", "id text attachments reply_to mode turn_id question_sequence user_input skipped_question_ids plan_action message_id queue_action queue_version", "id", "Send a message or attachment, answer a pending question with user_input, or decide a plan. Use answer to check progress.", false},
	{"answer", "id before", "id", "Read run status and recent final answers, including their times and the corresponding request.", true},
	{"queue", "id queue_action queue_version message_id", "id", "Read the queue or resume, steer or remove an entry at its current version.", false},
	{"stop", "id turn_id", "id", "Stop the active turn and retain the conversation.", false},
	{"archive", "id archived", "id archived", "Archive an idle session or restore it.", false},
	{"remove", "id", "id", "Delete a stopped, unarchived session and its conversation history.", false},
}

// Tools binds the common catalog to the host's session service.
func Tools(role Role, handle Handler) []tool.Tool {
	params := schema.ToParameters(schema.Generate(reflect.TypeFor[Input]()))
	items := make([]tool.Tool, 0, len(sessionOperations))
	for _, op := range sessionOperations {
		fields := map[string]any{}
		for _, key := range strings.Fields(op.fields) {
			if role.allows(op.name, key) {
				fields[key] = params[key]
			}
		}
		if op.name == "send" && fields["queue_action"] != nil {
			fields["queue_action"] = map[string]any{"type": "string", "enum": []string{"keep", "clear"}}
		}
		if op.name == "queue" {
			fields["queue_action"] = map[string]any{"type": "string", "enum": []string{"resume", "steer", "remove"}}
		}
		schema := map[string]any{"type": "object", "properties": fields, "additionalProperties": false}
		if fields["queue_action"] != nil {
			schema["dependentRequired"] = map[string][]string{"queue_action": {"queue_version"}}
		}
		if op.required != "" {
			schema["required"] = strings.Fields(op.required)
		}
		raw, err := json.Marshal(schema)
		if err != nil {
			panic(err)
		}
		effect := tool.EffectState
		if op.read {
			effect = tool.EffectRead
		} else if op.name == "remove" {
			effect = tool.EffectDelete
		}
		def := tool.Definition{Name: "clara__session__" + op.name, Description: op.description, InputSchema: raw, OutputSchema: json.RawMessage(`{"type":"object"}`), Effects: []tool.Effect{effect}, ParallelSafe: op.read}
		items = append(items, tool.FuncWithCall(def, func(ctx context.Context, in Input, call model.ToolCall) (tool.Result, error) {
			if message := in.sessionValidationError(op.name); message != "" {
				return tool.ErrorResult(message), nil
			}
			value, err := handle(ctx, op.name, in, core.ScriptRequestID(ctx, call.ID))
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			if status, ok := value.(string); ok {
				value = map[string]string{"status": status}
			}
			body, err := json.Marshal(value)
			if err != nil {
				return tool.Result{}, err
			}
			result := tool.TextResult(string(body))
			result.ScriptValue = value
			return result, nil
		}))
	}
	return items
}

func (in Input) sessionValidationError(op string) string {
	if op != "list" && op != "make" && in.ID == "" {
		return "Provide a target session id."
	}
	if in.Cwd != nil && strings.TrimSpace(*in.Cwd) == "" {
		return "Provide a working directory."
	}
	if in.Before < 0 || in.Limit < 0 || in.QueueVersion < 0 {
		return "Offsets, limits and versions must not be negative."
	}
	switch op {
	case "configure":
		if in.Title == "" && in.Pinned == nil && in.ModelAlias == nil && in.Effort == nil && in.RuntimeMode == nil && in.PlanMode == nil && in.Cwd == nil {
			return "Provide a setting to change."
		}
	case "send":
		if in.QueueAction != "" && in.Mode != "steer" {
			return "queue_action requires mode=steer."
		}
		if in.UserInput != nil || len(in.SkippedQuestionIDs) > 0 {
			if in.TurnID == "" || in.PlanAction != "" || in.Text != "" || len(in.Attachments) > 0 || in.ReplyTo != "" || in.QueueAction != "" {
				return "Use turn_id with user_input separately from messages or plan decisions."
			}
		} else if in.PlanAction != "" {
			if in.MessageID == "" {
				return "plan_action requires message_id."
			}
			if in.PlanAction == "revise" && strings.TrimSpace(in.Text) == "" {
				return "Provide plan revision feedback in text."
			}
		} else if strings.TrimSpace(in.Text) == "" && len(in.Attachments) == 0 {
			return "Provide text, attachments, user_input or plan_action."
		}
	case "queue":
		if in.QueueAction != "" && in.QueueAction != "resume" && in.MessageID == "" {
			return "Provide a queued message_id."
		}
	}
	return ""
}
