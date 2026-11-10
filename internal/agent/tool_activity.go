package agent

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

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
	result, err := s.DB.ExecContext(ctx, `INSERT INTO events(conversation_id,turn_id,kind,body,created_at)
	VALUES(?,?,'tool.call',?,?)`, j.conversation, j.turn, string(body), now())
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func recordToolResult(ctx context.Context, connection executor, j job, call int64, result model.ToolResultContent) error {
	activity := ToolActivity{Call: call, Status: "completed"}
	var output string
	switch value := result.Result.(type) {
	case model.ToolResultOutputContentText:
		output = value.Text
		if result.ToolName == "exec_command" && strings.HasPrefix(output, "Exit ") {
			line, _, _ := strings.Cut(output, "\n")
			if code, err := strconv.Atoi(strings.TrimPrefix(line, "Exit ")); err == nil && code != 0 {
				activity.Status = "failed"
			}
		}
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

func (s *Service) ToolCallDetails(ctx context.Context, account, conversation string, sequence int64) (input, output ToolActivity, err error) {
	var call, result string
	err = s.DB.QueryRowContext(ctx, `SELECT e.body,coalesce((
	SELECT r.body FROM events r WHERE r.turn_id=e.turn_id AND r.conversation_id=e.conversation_id
	AND r.kind='tool.result' AND json_extract(r.body,'$.call')=e.sequence ORDER BY r.sequence DESC LIMIT 1
	),'') FROM events e JOIN conversations c ON c.id=e.conversation_id
	WHERE e.sequence=? AND e.kind='tool.call' AND c.id=? AND c.account_id=?`, sequence, conversation, account).Scan(&call, &result)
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
