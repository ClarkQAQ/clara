// Package question binds user input and recovers pending questions from call receipts.
package question

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/id"
)

const (
	Ask      = "clara__question__ask"
	AskAsync = "clara__question__ask_async"
)

func IsTool(name string) bool { return name == Ask || name == AskAsync }

type Question struct {
	ID                 string   `json:"id"`
	Text               string   `json:"text"`
	Header             string   `json:"header,omitempty"`
	Options            []string `json:"options,omitempty"`
	OptionDescriptions []string `json:"option_descriptions,omitempty"`
	Recommended        string   `json:"recommended,omitempty"`
	ItemID             string   `json:"questionItemId,omitempty"`
}

type Batch struct {
	ID        string     `json:"id"`
	Sync      bool       `json:"sync"`
	Questions []Question `json:"questions"`
}

type Reply struct {
	QuestionItemID string `json:"questionItemId"`
	Question       string `json:"question"`
	Answer         string `json:"answer"`
}

type Replies []Reply

const questionSchema = `{
 "type":"object","additionalProperties":false,"required":["questions"],
 "properties":{"questions":{"type":"array","minItems":1,"items":{
  "type":"object","additionalProperties":false,"required":["id"],
  "if":{"not":{"required":["question"]}},"then":{"required":["text"]},
  "properties":{
   "id":{"type":"string","description":"Nonblank and unique within this call."},
   "text":{"type":"string","description":"Nonblank question. Required unless question is supplied."},
   "question":{"type":"string","description":"Alternative to text."},
   "header":{"type":"string"},
   "recommended":{"type":"string","description":"Must match an option label."},
   "option_descriptions":{"type":"array","description":"One per option, in order. Inline descriptions take precedence.","items":{"type":"string"}},
   "options":{"type":"array","description":"Omit for free text. Custom answers are always allowed.","items":{"anyOf":[
     {"type":"string"},{"type":"object","additionalProperties":false,"required":["label"],
      "properties":{"label":{"type":"string"},"description":{"type":"string"}}}
   ]}}
  }
 }}}
}`

type questionArgs struct {
	Questions []json.RawMessage `json:"questions"`
}

func (in questionArgs) parse() ([]Question, error) {
	var questions []Question
	for index, raw := range in.Questions {
		var q Question
		var fields struct {
			*Question
			Prompt  string            `json:"question"`
			Choices []json.RawMessage `json:"options"`
		}
		fields.Question = &q
		if err := json.Unmarshal(raw, &fields); err != nil {
			return nil, err
		}
		if q.Text == "" {
			q.Text = fields.Prompt
		}
		for i, choice := range fields.Choices {
			var option struct{ Label, Description string }
			if json.Unmarshal(choice, &option.Label) != nil {
				if err := json.Unmarshal(choice, &option); err != nil {
					return nil, err
				}
			}
			q.Options = append(q.Options, option.Label)
			if option.Description != "" {
				if len(q.OptionDescriptions) == 0 {
					q.OptionDescriptions = make([]string, len(fields.Choices))
				}
				if len(q.OptionDescriptions) != len(fields.Choices) {
					return nil, fmt.Errorf("questions[%d].option_descriptions must match options by position", index)
				}
				q.OptionDescriptions[i] = option.Description
			}
		}
		questions = append(questions, q)
	}
	return questions, Validate(questions)
}

func Validate(questions []Question) error {
	if len(questions) == 0 {
		return errors.New("provide at least one question")
	}
	seen := make(map[string]bool, len(questions))
	for i, q := range questions {
		if strings.TrimSpace(q.ID) == "" {
			return fmt.Errorf("questions[%d].id must be nonblank", i)
		}
		if seen[q.ID] {
			return fmt.Errorf("questions[%d].id must be unique within this call", i)
		}
		if strings.TrimSpace(q.Text) == "" {
			return fmt.Errorf("questions[%d] requires nonblank text or question", i)
		}
		seen[q.ID] = true
		for j, option := range q.Options {
			if strings.TrimSpace(option) == "" {
				return fmt.Errorf("questions[%d].options[%d] requires a nonblank label", i, j)
			}
		}
		if q.Recommended != "" && !slices.Contains(q.Options, q.Recommended) {
			return fmt.Errorf("questions[%d].recommended must match an option label", i)
		}
		if len(q.OptionDescriptions) != 0 && len(q.OptionDescriptions) != len(q.Options) {
			return fmt.Errorf("questions[%d].option_descriptions must match options by position", i)
		}
	}
	return nil
}

type questionReceipt struct {
	Status string `json:"status"`
	ID     string `json:"question_id"`
}

func Tools() []tool.Tool {
	const description = " Group related questions. Provide id and text for each, plus options if needed. Answers arrive in <send_user_message_question_reply>. Skipped items are omitted."
	makeTool := func(name, usage string, output json.RawMessage) tool.Tool {
		return tool.Func(tool.Definition{Name: name, Description: usage + description, InputSchema: json.RawMessage(questionSchema), OutputSchema: output, Effects: []tool.Effect{tool.EffectInteraction}}, func(_ context.Context, in questionArgs) (tool.Result, error) {
			if _, err := in.parse(); err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			raw, err := json.Marshal(questionReceipt{"posted", id.New("msg")})
			result := tool.TextResult(string(raw))
			result.StopTurn = name == Ask
			return result, err
		})
	}
	return []tool.Tool{
		makeTool(Ask, "Ask for a decision required before continuing. The script pauses until you receive an array of {questionItemId, question, answer}.", tool.ResultSchema[Replies]()),
		makeTool(AskAsync, "Ask while continuing independent work in the current turn. Returns a posting receipt.", tool.ResultSchema[questionReceipt]()),
	}
}

// Bind lets other questions in the same script batch finish, then
// stops before steering or automatic plan continuation can start another step.
func Bind(call *core.AgentStreamCall) {
	var stop atomic.Bool
	authorize, record := call.AuthorizeTool, call.OnToolResult
	call.AuthorizeTool = func(ctx context.Context, info model.ToolInfo, c model.ToolCall) error {
		if stop.Load() && !IsTool(info.Name) {
			return errors.New("not executed: waiting for a user decision")
		}
		if authorize != nil {
			return authorize(ctx, info, c)
		}
		return nil
	}
	call.OnToolResult = func(r model.ToolResultContent) error {
		// A checkpoint can restore a posted question without invoking it again.
		if r.StopTurn && !r.ProviderExecuted && (r.ToolName == Ask ||
			r.ToolName == "codemode" && len(core.ScriptDetails(r.ClientMetadata).Waiting) > 0) {
			stop.Store(true)
		}
		if record != nil {
			return record(r)
		}
		return nil
	}
	call.StopWhen = append(call.StopWhen, func([]core.StepResult) bool { return stop.Load() })
}

// Collect joins local calls with successful receipts for one model step.
// A receipt survives checkpoint recovery even if the provider reuses a call ID.
func Collect(messages []model.Message) *Batch {
	var calls []model.ToolCallPart
	receipts := map[string]string{}
	for _, m := range core.NestedMessages(messages) {
		for _, part := range m.Content {
			if c, ok := model.AsMessagePart[model.ToolCallPart](part); ok && !c.ProviderExecuted && IsTool(c.ToolName) {
				calls = append(calls, c)
				receipts[c.ToolCallID] = ""
				continue
			}
			r, ok := model.AsMessagePart[model.ToolResultPart](part)
			if !ok || r.ProviderExecuted {
				continue
			}
			if _, asked := receipts[r.ToolCallID]; !asked {
				continue
			}
			if value, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](r.Output); ok {
				var receipt questionReceipt
				if json.Unmarshal([]byte(value.Text), &receipt) == nil && receipt.Status == "posted" {
					receipts[r.ToolCallID] = receipt.ID
				}
			}
		}
	}
	var batch Batch
	for _, c := range calls {
		source := receipts[c.ToolCallID]
		if source == "" {
			continue
		}
		var in questionArgs
		if json.Unmarshal([]byte(c.Input), &in) != nil {
			continue
		}
		qs, err := in.parse()
		if err != nil {
			continue
		}
		if batch.ID == "" {
			batch.ID = source
		}
		batch.Sync = batch.Sync || c.ToolName == Ask
		for i, q := range qs {
			q.ItemID = ItemID(c.ToolName, source, i)
			if len(calls) > 1 {
				q.ID = q.ItemID
			}
			batch.Questions = append(batch.Questions, q)
		}
	}
	if batch.ID == "" {
		return nil
	}
	return &batch
}

func ItemID(name, source string, index int) string {
	raw, _ := json.Marshal([]any{name, source, index})
	return string(raw)
}

func (b Batch) Replies(answers map[string]string) Replies {
	var replies Replies
	for _, q := range b.Questions {
		if answer := answers[q.ID]; strings.TrimSpace(answer) != "" {
			replies = append(replies, Reply{q.ItemID, q.Text, answer})
		}
	}
	return replies
}

func (b Batch) Answer(answers map[string]string) model.Message {
	message := model.NewUserMessage(b.Replies(answers).ModelText())
	message.Metadata = &model.MessageMetadata{Kind: "user", TurnID: id.New("turn"), QuestionID: b.ID}
	return message
}

const replyStart = "<send_user_message_question_reply>\n"
const replyEnd = "\n</send_user_message_question_reply>"

func (r Replies) ModelText() string {
	raw, _ := json.Marshal(r)
	return replyStart + string(raw) + replyEnd
}

func ParseReplies(text string) Replies {
	if !strings.HasPrefix(text, replyStart) || !strings.HasSuffix(text, replyEnd) {
		return nil
	}
	var replies Replies
	if json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(text, replyStart), replyEnd)), &replies) != nil {
		return nil
	}
	for _, r := range replies {
		if r.QuestionItemID == "" || r.Question == "" || strings.TrimSpace(r.Answer) == "" {
			return nil
		}
	}
	return replies
}

func (r Replies) Display() string {
	var pairs []string
	for _, item := range r {
		pairs = append(pairs, "> "+strings.ReplaceAll(item.Question, "\n", "\n> ")+"\n"+item.Answer)
	}
	return strings.Join(pairs, "\n\n")
}

func (q Question) Display() string {
	lines := []string{q.Text}
	for i, option := range q.Options {
		if len(q.OptionDescriptions) > i && q.OptionDescriptions[i] != "" {
			option += " — " + q.OptionDescriptions[i]
		}
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, option))
	}
	return strings.Join(lines, "\n")
}

func (b Batch) Display() string {
	var blocks []string
	for _, q := range b.Questions {
		blocks = append(blocks, q.Display())
	}
	return strings.Join(blocks, "\n\n")
}
