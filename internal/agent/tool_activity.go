package agent

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/run"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
	entsql "entgo.io/ent/dialect/sql"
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
		Cmd, Path, Query, Pattern, URL, Term, Name, Voice string
	}
	_ = json.Unmarshal([]byte(call.Input), &args)
	activity := ToolActivity{Name: call.ToolName, Category: "tool", Status: "running"}
	var label string
	switch call.ToolName {
	case "exec_command":
		activity.Category, label = "shell", args.Cmd
	case "read", "list", "stat", "read_skill", inboxReadToolName:
		activity.Category, label = "read", args.Path
		if label == "" {
			label = args.Name
		}
	case "grep", "glob", "search", "message_search", "conversation_search", mcpSearchName:
		activity.Category = "search"
		label = strings.TrimSpace(strings.Join([]string{args.Path, args.Query, args.Pattern, args.Term}, " "))
	case documentToolName:
		activity.Category, label = "document", args.Path
	case pdfReadToolName:
		activity.Category, label = "pdf", args.Path
	case asrToolName:
		activity.Category, label = "asr", args.Path
	case "speech_generate":
		activity.Category, label = "speech", args.Voice
	case "web_search", "web_fetch", "web_search_preview":
		activity.Category, label = "web", args.URL
		if label == "" {
			label = args.Query
		}
	}
	if j.mcp != nil {
		if item, ok := j.mcp.items[call.ToolName]; ok {
			activity.Category, label = "mcp", item.service+" · "+item.Name
		}
	}
	activity.Label, _ = clipActivity(strings.Join(strings.Fields(label), " "), 240)
	if call.ToolName == imageViewToolName {
		activity.Category = "read"
	} else if isCalendarTool(call.ToolName) {
		activity.Category = "calendar"
	}
	if call.ToolName != imageViewToolName {
		activity.Detail, activity.Clipped = clipActivity(call.Input, 16<<10)
	}
	if call.ProviderExecuted {
		activity.Status = "completed"
	}
	body, err := json.Marshal(activity)
	if err != nil {
		return 0, err
	}
	var sequence int64
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockConversation(ctx, tx, j.conversation); err != nil {
			return err
		}
		if _, err := tx.Run.Query().Where(run.IDEQ(j.turn), run.ConversationIDEQ(j.conversation),
			run.StateEQ(run.StateRunning)).OnlyID(ctx); err != nil {
			return err
		}
		saved, err := s.DB.AppendTimeline(ctx, tx, store.TimelineEvent{
			ConversationID: j.conversation, TurnID: j.turn, Kind: "tool.call", Body: string(body), CreatedAt: now(),
		})
		if err == nil {
			sequence = saved.ID
		}
		return err
	})
	return sequence, err
}

func recordToolResult(ctx context.Context, db *store.Store, tx *ent.Tx, j job, call int64, result model.ToolResultContent) error {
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
	_, err = db.AppendTimeline(ctx, tx, store.TimelineEvent{
		ConversationID: j.conversation, TurnID: j.turn, Kind: "tool.result", Body: string(body), CreatedAt: now(),
	})
	return err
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

func (s *Service) ToolCallDetails(ctx context.Context, account, id string, sequence int64) (input, output ToolActivity, err error) {
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		call, err := tx.Event.Query().Where(event.IDEQ(sequence), event.KindEQ("tool.call"),
			event.ConversationIDEQ(id), event.HasConversationWith(conversation.AccountIDEQ(account))).Only(ctx)
		if err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(call.Body), &input); err != nil {
			return err
		}
		output.Status = input.Status
		results, err := tx.Event.Query().Where(event.ConversationIDEQ(id), event.TurnIDEQ(call.TurnID),
			event.KindEQ("tool.result")).Order(event.ByID(entsql.OrderDesc())).All(ctx)
		if err != nil {
			return err
		}
		for _, candidate := range results {
			var result ToolActivity
			if json.Unmarshal([]byte(candidate.Body), &result) == nil && result.Call == sequence {
				output = result
				break
			}
		}
		return nil
	})
	return input, output, err
}

func toolProgress(messages []model.Message) string {
	var text strings.Builder
	for _, message := range messages {
		if message.Role != model.MessageRoleAssistant {
			continue
		}
		for _, part := range message.Content {
			if value, ok := model.AsMessagePart[model.TextPart](part); ok {
				text.WriteString(value.Text)
			}
		}
	}
	return text.String()
}
