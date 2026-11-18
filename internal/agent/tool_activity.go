package agent

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

	"clara-cloud/internal/db/query"
	"clara-code/pkg/model"
)

type ToolActivity struct {
	Call     int64  `json:"call,omitempty"`
	Name     string `json:"name,omitempty"`
	Category string `json:"category,omitempty"`
	Label    string `json:"label,omitempty"`
	Status   string `json:"status,omitempty"`
	Detail   string `json:"detail,omitempty"`
	Clipped  bool   `json:"clipped,omitempty"`
}

func clipActivity(value string, limit int) (string, bool) {
	value = strings.ToValidUTF8(value, "�")
	if len(value) <= limit {
		return value, false
	}
	for !utf8.RuneStart(value[limit]) {
		limit--
	}
	return value[:limit], true
}

func (s *Service) recordToolCall(ctx context.Context, j job, call model.ToolCallContent) (int64, error) {
	var args struct {
		Cmd, Path, Query, Pattern, URL, Term, Name string
	}
	_ = json.Unmarshal([]byte(call.Input), &args)
	activity := ToolActivity{Name: call.ToolName, Category: "tool", Status: "running"}
	var label string
	switch call.ToolName {
	case "exec_command":
		activity.Category, label = "shell", args.Cmd
	case "read", "list", "stat", "read_skill":
		activity.Category, label = "read", args.Path
		if label == "" {
			label = args.Name
		}
	case "grep", "glob", "message_search":
		activity.Category = "search"
		label = strings.TrimSpace(strings.Join([]string{args.Path, args.Query, args.Pattern, args.Term}, " "))
	case "web_search", "web_fetch", "web_search_preview":
		activity.Category, label = "web", args.URL
		if label == "" {
			label = args.Query
		}
	}
	activity.Label, _ = clipActivity(strings.Join(strings.Fields(label), " "), 240)
	activity.Detail, activity.Clipped = clipActivity(call.Input, 16<<10)
	if call.ProviderExecuted {
		activity.Status = "completed"
	}
	body, err := json.Marshal(activity)
	if err != nil {
		return 0, err
	}
	return s.DB.Q.InsertAgentToolCallEvent(ctx, query.InsertAgentToolCallEventParams{ConversationID: j.conversation, TurnID: j.turn, Body: string(body), CreatedAt: now()})
}

func recordToolResult(ctx context.Context, connection query.DBTX, j job, call int64, result model.ToolResultContent) error {
	activity := ToolActivity{Call: call, Status: "completed"}
	var output string
	switch value := result.Result.(type) {
	case model.ToolResultOutputContentText:
		output = value.Text
		activity.Status = toolTextStatus(result.ToolName, output)
	case model.ToolResultOutputContentError:
		activity.Status = "failed"
		if value.Error != nil {
			output = value.Error.Error()
		}
	case model.ToolResultOutputContentMedia:
		output = value.Text
	}
	activity.Detail, activity.Clipped = clipActivity(output, 16<<10)
	body, err := json.Marshal(activity)
	if err != nil {
		return err
	}
	return insertEvent(ctx, connection, j.conversation, j.turn, "tool.result", string(body))
}

func toolTextStatus(name, text string) string {
	if name == "exec_command" && strings.HasPrefix(text, "Exit ") {
		line, _, _ := strings.Cut(text, "\n")
		if code, err := strconv.Atoi(strings.TrimPrefix(line, "Exit ")); err == nil && code != 0 {
			return "failed"
		}
	}
	return "completed"
}

func (s *Service) ToolCallDetails(ctx context.Context, account, conversation string, sequence int64) (input, output ToolActivity, err error) {
	var call, result string
	details, queryErr := s.DB.Q.AgentToolCallDetails(ctx, query.AgentToolCallDetailsParams{Sequence: sequence, ConversationID: conversation, AccountID: account})
	err = queryErr
	if err == nil {
		call, result = details.Body, details.Result
	}
	if err != nil {
		return input, output, err
	}
	if err = json.Unmarshal([]byte(call), &input); err != nil {
		return input, output, err
	}
	if result == "" {
		output.Status = input.Status
		return input, output, nil
	}
	err = json.Unmarshal([]byte(result), &output)
	return input, output, err
}

func toolProgress(messages []model.Message) string {
	var text strings.Builder
	for _, message := range messages {
		for _, part := range message.Content {
			if value, ok := model.AsMessagePart[model.TextPart](part); ok {
				text.WriteString(value.Text)
			}
		}
	}
	return text.String()
}
