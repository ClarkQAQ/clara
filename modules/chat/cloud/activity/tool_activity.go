package activity

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/run"
	msgcontract "clara/internal/selected/channels/agent/contract"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/redaction"
	turnstate "clara/internal/selected/chat/cloud/turn"
	store "clara/internal/store/cloud"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/media"
	"clara/pkg/tool/ocr"
	shelltool "clara/pkg/tool/shell"
	"clara/pkg/util/id"
)

type ToolActivity struct {
	Call         int64  `json:"call,omitempty"`
	CallID       string `json:"call_id,omitempty"`
	ParentCallID string `json:"parent_call_id,omitempty"`
	ScriptID     string `json:"script_id,omitempty"`
	Preview      string `json:"preview,omitempty"`
	Offset       int64  `json:"offset,omitempty"`
	Delta        string `json:"delta,omitempty"`
	OutputRef    string `json:"output_ref,omitempty"`
	Incomplete   bool   `json:"incomplete,omitempty"`
	Group        string `json:"group,omitempty"`
	OutputBytes  int64  `json:"output_bytes,omitempty"`
	ExitCode     *int32 `json:"exit_code,omitempty"`
	Name         string `json:"name,omitempty"`
	Category     string `json:"category,omitempty"`
	Label        string `json:"label,omitempty"`
	Status       string `json:"status,omitempty"`
	Detail       string `json:"detail,omitempty"`
	Clipped      bool   `json:"clipped,omitempty"`
}

func ClipActivity(value string, limit int) (string, bool) {
	value = strings.ToValidUTF8(value, "�")
	if len(value) <= limit {
		return value, false
	}
	for !utf8.RuneStart(value[limit]) {
		limit--
	}
	return value[:limit], true
}

// Historical calls retain their original name and output metadata.
func ShellActivity(name string) bool { return name == "shell" || name == "bash" }

func (s *Service) RecordToolCall(ctx context.Context, j turnstate.Job, call model.ToolCallContent) (int64, error) {
	var args struct {
		Code, Cmd, Command, Path, Query, Pattern, URL, Term, Name, Voice, Ref string
	}
	_ = json.Unmarshal([]byte(call.Input), &args)
	activity := ToolActivity{CallID: call.ToolCallID, ParentCallID: call.ParentToolCallID, ScriptID: call.ScriptID, Group: core.ToolGroup(call.ToolName), Name: call.ToolName, Category: "tool", Status: "running"}
	var label string
	switch call.ToolName {
	case "codemode":
		activity.Category = "script"
		label, _, _ = strings.Cut(strings.TrimSpace(args.Code), "\n")
	case "shell", "bash":
		activity.Category, label = "shell", args.Command
	case "exec_command":
		activity.Category, label = "shell", args.Cmd
	case "write", "edit":
		label = args.Path
	case "read", "clara__library__stat", "clara__context__read", "clara__outbox__read", msgcontract.InboxReadToolName:
		activity.Category, label = "read", args.Path
		if label == "" {
			label = args.Name
		}
		if label == "" && call.ToolName == "read" {
			label = args.Ref
		}
	case "clara__library__list", "clara__library__search", "clara__inbox__list", "clara__outbox__list", "clara__context__list", "clara__session__list":
		activity.Category = "search"
		label = strings.TrimSpace(strings.Join([]string{args.Path, args.Query, args.Pattern, args.Term}, " "))
	case ocr.ToolName:
		activity.Category, label = "document", args.Path

	case media.ASRName:
		activity.Category, label = "asr", args.Path
	case "clara__speech__generate":
		activity.Category, label = "speech", args.Voice
	case "clara__web__search", "clara__web__fetch", "web_search_preview":
		activity.Category, label = "web", args.URL
		if label == "" {
			label = args.Query
		}
	}
	if strings.HasPrefix(call.ToolName, "clara__terminal__") {
		activity.Category, label = "shell", args.Command
		if label == "" {
			label = strings.TrimPrefix(call.ToolName, "clara__terminal__") + " " + args.Name
		}
	}
	if j.MCP != nil {
		if item, ok := j.MCP.Items[call.ToolName]; ok {
			activity.Category, label = "mcp", item.Service+" · "+item.Name
		}
	}
	activity.Label, _ = ClipActivity(strings.Join(strings.Fields(label), " "), 240)
	if call.ToolName == redaction.ImageViewToolName {
		activity.Category = "read"
	} else {
		for category, contains := range categories {
			if contains(call.ToolName) {
				activity.Category = category
				break
			}
		}
	}
	if redaction.PrivateImageCall(call.ToolName, call.Input) {
		activity.Label = ""
	} else {
		activity.Detail = call.Input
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
		if _, err := s.DB.LockConversation(ctx, tx, j.Conversation); err != nil {
			return err
		}
		if _, err := tx.Run.Query().Where(run.IDEQ(j.Turn), run.ConversationIDEQ(j.Conversation),
			run.StateEQ(run.StateRunning)).OnlyID(ctx); err != nil {
			return err
		}
		saved, err := s.DB.AppendTimeline(ctx, tx, store.TimelineEvent{
			ConversationID: j.Conversation, TurnID: j.Turn, Kind: "tool.call", Body: string(body), CreatedAt: host.Now(),
		})
		if err == nil {
			sequence = saved.ID
		}
		return err
	})
	return sequence, err
}

func RecordToolResult(ctx context.Context, db *store.Store, tx *ent.Tx, j turnstate.Job, call int64, result model.ToolResultContent) error {
	activity := ToolActivity{Call: call, Status: "completed"}
	var output string
	switch value := result.Result.(type) {
	case model.ToolResultOutputContentText:
		output = value.Text
		activity.Status = ToolTextStatus(result.ToolName, output)
	case model.ToolResultOutputContentError:
		activity.Status = "failed"
		if value.Error != nil {
			output = value.Error.Error()
		}
	case model.ToolResultOutputContentMedia:
		output = value.Text
	}
	activity.Detail = output
	if result.ToolName == "codemode" {
		script := core.ScriptDetails(result.ClientMetadata)
		activity.OutputRef, activity.OutputBytes = script.OutputRef, script.OutputBytes
		activity.Incomplete = script.OutputIncomplete
	} else if shell := shelltool.OutputDetails(result.ClientMetadata); shell != nil {
		activity.OutputRef = shell.Ref
		activity.OutputBytes = shell.Bytes
		if !shell.Cancelled && !shell.TimedOut && !shell.Incomplete {
			activity.ExitCode = new(int32(shell.ExitCode))
		}
		activity.Incomplete = shell.Incomplete || shell.Cancelled || shell.TimedOut || shell.SaveError != ""
		if shell.Cancelled {
			activity.Status = "cancelled"
		} else if shell.ExitCode != 0 || shell.TimedOut || shell.Incomplete {
			activity.Status = "failed"
		}
	}
	if activity.OutputRef != "" {
		activity.Detail = ""
	}
	if ShellActivity(result.ToolName) && activity.ExitCode != nil {
		// The status header is for the model. The UI has the exit code already.
		_, text, _ := strings.Cut(output, "\n")
		activity.Preview = lastOutputLine(text)
	} else if activity.Status == "failed" || activity.Status == "cancelled" {
		if result.ToolName == "codemode" {
			if index := strings.LastIndex(output, "\nScript error: "); index >= 0 {
				output = output[index+1:]
			}
			output = strings.TrimPrefix(output, "Script error: ")
		}
		line, _, _ := strings.Cut(strings.TrimSpace(output), "\n")
		activity.Preview, _ = ClipActivity(line, 240)
	}
	return saveActivityResult(ctx, db, tx, j, activity)
}

func lastOutputLine(text string) string {
	last := strings.TrimSpace(text)
	preview, _ := ClipActivity(last[strings.LastIndexByte(last, '\n')+1:], 240)
	return preview
}

// The first field of output and result events is the owning call sequence.
func CallPrefix(sequence int64) string {
	return fmt.Sprintf(`{"call":%d,`, sequence)
}

func saveActivityResult(ctx context.Context, db *store.Store, tx *ent.Tx, j turnstate.Job, activity ToolActivity) error {
	if activity.OutputRef != "" {
		if _, err := tx.Event.Delete().Where(event.TurnIDEQ(j.Turn), event.KindEQ("tool.output"), event.BodyHasPrefix(CallPrefix(activity.Call))).Exec(ctx); err != nil {
			return err
		}
	}
	body, err := json.Marshal(activity)
	if err != nil {
		return err
	}
	_, err = db.AppendTimeline(ctx, tx, store.TimelineEvent{
		ConversationID: j.Conversation, TurnID: j.Turn, Kind: "tool.result", Body: string(body), CreatedAt: host.Now(),
	})
	return err
}

// Settle calls left open at a stop or a restart. Command receipts are saved
// before activity completion, so a crash between those writes need not lose output.
func (s *Service) SettleOpenActivities(ctx context.Context, tx *ent.Tx, j turnstate.Job, state *checkpoint.State) error {
	rows, err := tx.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindIn("tool.call", "tool.result", "tool.output")).Order(event.ByID()).All(ctx)
	if err != nil {
		return err
	}
	open := map[int64]ToolActivity{}
	deltas := map[int64]*strings.Builder{}
	for _, row := range rows {
		var a ToolActivity
		if json.Unmarshal([]byte(row.Body), &a) != nil {
			continue
		}
		switch row.Kind {
		case "tool.call":
			if a.Status == "running" {
				open[row.ID] = a
			}
		case "tool.result":
			delete(open, a.Call)
		case "tool.output":
			if deltas[a.Call] == nil {
				deltas[a.Call] = new(strings.Builder)
			}
			deltas[a.Call].WriteString(a.Delta)
		}
	}
	if len(open) == 0 {
		return nil
	}
	var pending struct {
		ID       string
		Receipts map[string]core.ScriptReceipt
		Values   map[string]json.RawMessage
	}
	if len(state.Script) > 0 {
		if err := json.Unmarshal(state.Script, &pending); err != nil {
			return err
		}
	}
	for _, row := range rows {
		call, ok := open[row.ID]
		if !ok {
			continue
		}
		receipt, saved := pending.Receipts[call.CallID]
		if saved && call.ScriptID != "" && pending.ID == call.ScriptID && receipt.Name == call.Name {
			if err := s.restoreActivity(ctx, tx, j, row.ID, receipt, pending.Values[call.CallID]); err != nil {
				return err
			}
			continue
		}
		result := ToolActivity{Call: row.ID, Status: "interrupted", Incomplete: ShellActivity(call.Name)}
		if buf := deltas[row.ID]; buf != nil {
			result.OutputRef = id.New("output")
			result.OutputBytes = int64(buf.Len())
			result.Preview = lastOutputLine(buf.String())
			if err := tx.ToolOutput.Create().SetID(result.OutputRef).SetConversationID(j.Conversation).SetContent([]byte(buf.String())).Exec(store.WithoutDebugLogging(ctx)); err != nil {
				return err
			}
		}
		if err := saveActivityResult(ctx, s.DB, tx, j, result); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) restoreActivity(ctx context.Context, tx *ent.Tx, j turnstate.Job, sequence int64, receipt core.ScriptReceipt, value json.RawMessage) error {
	if ShellActivity(receipt.Name) && shelltool.OutputDetails(receipt.Metadata) != nil {
		var command shelltool.Output
		_ = json.Unmarshal(value, &command)
		return RecordToolResult(ctx, s.DB, tx, j, sequence, model.ToolResultContent{ToolName: receipt.Name, ToolCallID: receipt.ID, ClientMetadata: receipt.Metadata, Result: model.ToolResultOutputContentText{Text: receipt.Text + command.Output}})
	}
	result := ToolActivity{Call: sequence, Status: "completed", Detail: receipt.Text}
	switch {
	case receipt.Rejected || receipt.Error != "":
		result.Status, result.Detail = "failed", receipt.Error
		result.Preview, _ = ClipActivity(strings.TrimSpace(receipt.Error), 240)
	case len(value) > 0 && !redaction.PrivateImageCall(receipt.Name, string(receipt.Args)):
		if err := json.Unmarshal(value, &result.Detail); err != nil {
			result.Detail = string(value)
		}
	case result.Detail == "":
		result.Incomplete = true
	}
	return saveActivityResult(ctx, s.DB, tx, j, result)
}

func ToolTextStatus(name, text string) string {
	if (ShellActivity(name) || name == "exec_command") && strings.HasPrefix(text, "Exit ") {
		line, _, _ := strings.Cut(text, "\n")
		if code, err := strconv.Atoi(strings.TrimPrefix(line, "Exit ")); err == nil && code != 0 {
			return "failed"
		}
	}
	return "completed"
}

func LiveOutputPage(ctx context.Context, tx *ent.Tx, call *ent.Event, offset int64, limit int, output *ToolActivity) error {
	// Batch event reads to avoid materializing a growing transcript for each
	// request. Keep only the requested bytes and a lookahead for the page end.
	const batch = 32
	q := tx.Event.Query().Where(event.TurnIDEQ(call.TurnID), event.KindEQ("tool.output"),
		event.BodyHasPrefix(CallPrefix(call.ID))).Order(event.ByID()).Limit(batch)
	var buf strings.Builder
	next, cursor := offset, call.ID
	for buf.Len() <= limit {
		rows, err := q.Clone().Where(event.IDGT(cursor)).Select(event.FieldID, event.FieldBody).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			cursor = row.ID
			var chunk ToolActivity
			if err := json.Unmarshal([]byte(row.Body), &chunk); err != nil {
				return err
			}
			if chunk.Offset > next {
				output.Incomplete = true
				break
			}
			output.OutputBytes = chunk.Offset + int64(len(chunk.Delta))
			if output.OutputBytes <= next {
				continue
			}
			part := chunk.Delta[next-chunk.Offset:]
			buf.WriteString(part[:min(len(part), limit+1-buf.Len())])
			next = offset + int64(buf.Len())
			if buf.Len() > limit {
				break
			}
		}
		if output.Incomplete || len(rows) < batch {
			break
		}
	}
	output.Detail, output.Offset = buf.String(), offset
	return nil
}

func ToolProgress(messages []model.Message) string {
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
