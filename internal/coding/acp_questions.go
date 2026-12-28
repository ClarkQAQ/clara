package coding

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"clara/internal/setting"
	session "clara/internal/store/code"
	wire "clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	acp "github.com/coder/acp-go-sdk"
)

type acpQuestions struct {
	server     *core.ACPServer
	sid        acp.SessionId
	form, rich bool
	entry      *acpConversation
}

func questionSubmission(store *session.Store, in wire.QuestionSubmission) (session.PendingQuestion, error) {
	for _, q := range store.PendingQuestions() {
		if q.ID == in.ID && len(q.Replies(in.Answers)) == len(in.Answers) {
			return q, nil
		}
	}
	return session.PendingQuestion{}, acp.NewInvalidParams("invalid or already answered question group")
}

func (a acpQuestions) configure(ctx context.Context, req acp.PromptRequest, plans bool) (context.Context, core.AgentStreamCall, error) {
	var call core.AgentStreamCall
	var in wire.QuestionSubmission
	var err error
	chat := a.entry.chat
	raw, ok := req.Meta[wire.QuestionResponse]
	switch {
	case a.rich && ok:
		body, _ := json.Marshal(raw)
		if json.Unmarshal(body, &in) != nil {
			return ctx, call, acp.NewInvalidParams("invalid question response")
		}
	case a.form && len(req.Prompt) == 1 && req.Prompt[0].Text != nil && strings.TrimSpace(req.Prompt[0].Text.Text) == "/answer":
		pending := chat.Store.PendingQuestions()
		if len(pending) == 0 {
			return ctx, call, acp.NewInvalidParams("no pending questions")
		}
		in.ID = pending[0].ID
		in.Answers, err = a.elicit(ctx, pending[0])
		if err != nil {
			return ctx, call, err
		}
	}
	chat.startMu.Lock()
	defer chat.startMu.Unlock()
	if err := chat.ensureModel(ctx); err != nil {
		if errors.Is(err, setting.ErrCloudLogin) {
			err = acp.NewAuthRequired(nil)
		}
		return ctx, call, err
	}
	if in.ID != "" || a.rich && ok {
		pending, err := questionSubmission(chat.Store, in)
		if err != nil {
			return ctx, call, err
		}
		if len(in.Answers) == 0 {
			if err := chat.Store.SkipQuestions(in.ID); err != nil {
				return ctx, call, err
			}
			return ctx, call, core.ErrPromptHandled
		}
		mode := prompt.Execute
		if a.entry.currentMode() == "plan" {
			mode = prompt.Plan
		}
		ctx, call, err = chat.answerCall(ctx, mode, pending, pending.Answer(in.Answers))
		if err != nil {
			return ctx, call, err
		}
	} else {
		ctx, call, err = a.entry.configurePrompt(ctx, req, plans)
		if err != nil {
			return ctx, call, err
		}
	}
	finish := call.OnStepFinish
	call.OnStepFinish = func(step core.StepResult) error {
		if finish != nil {
			if err := finish(step); err != nil {
				return err
			}
		}
		if batch := tool.CollectQuestions(step.Messages); batch != nil {
			return a.post(ctx, *batch, true)
		}
		return nil
	}
	return ctx, call, nil
}

func (a acpQuestions) post(ctx context.Context, b tool.QuestionBatch, pending bool) error {
	text := "\n\n" + a.entry.chat.Store.QuestionHistory(b) + "\n\n"
	if pending && a.form {
		commands := &acp.SessionAvailableCommandsUpdate{AvailableCommands: []acp.AvailableCommand{{Name: "answer", Description: "Answer pending questions"}}}
		if err := a.server.SendUpdate(ctx, a.sid, acp.SessionUpdate{AvailableCommandsUpdate: commands}); err != nil {
			return err
		}
		text += "Use /answer to open the form or reply in chat.\n\n"
	}
	update := acp.UpdateAgentMessageText(text)
	if pending && a.rich {
		update.AgentMessageChunk.Meta = map[string]any{wire.QuestionGroup: FormQuestions(b)}
	}
	return a.server.SendUpdate(ctx, a.sid, update)
}

func (a acpQuestions) replay(ctx context.Context, history []model.Message) error {
	pending := map[string]tool.QuestionBatch{}
	for _, q := range a.entry.chat.Store.PendingQuestions() {
		pending[q.ID] = q.QuestionBatch
	}
	for i, m := range history {
		if m.Role == model.MessageRoleTool && i > 0 {
			if err := a.server.ReplayToolImages(ctx, a.sid, history[i-1], m); err != nil {
				return err
			}
			if batch := tool.CollectQuestions(history[i-1 : i+1]); batch != nil {
				_, open := pending[batch.ID]
				if err := a.post(ctx, *batch, open); err != nil {
					return err
				}
				delete(pending, batch.ID)
			}
			continue
		}
		text := session.Text(m)
		if text == "" || m.Metadata != nil && m.Metadata.Kind == model.MessageKindInternalTurn {
			continue
		}
		var update acp.SessionUpdate
		switch m.Role {
		case model.MessageRoleUser:
			if m.Metadata != nil && m.Metadata.QuestionID != "" {
				text = tool.ParseQuestionReplies(text).Display()
			}
			update = acp.UpdateUserMessageText(text)
		case model.MessageRoleAssistant:
			update = acp.UpdateAgentMessageText(text)
		default:
			continue
		}
		if err := a.server.SendUpdate(ctx, a.sid, update); err != nil {
			return err
		}
	}
	for _, q := range a.entry.chat.Store.PendingQuestions() {
		if _, ok := pending[q.ID]; ok {
			if err := a.post(ctx, q.QuestionBatch, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a acpQuestions) elicit(ctx context.Context, b session.PendingQuestion) (map[string]string, error) {
	schema := acp.UnstableElicitationSchema{Properties: map[string]any{}}
	for i, q := range b.Questions {
		key := "q" + strconv.Itoa(i)
		field := map[string]any{"type": "string", "title": q.Text}
		if len(q.Options) > 0 {
			field["enum"] = slices.Clone(q.Options)
			schema.Properties[key+".other"] = map[string]any{"type": "string", "title": "Custom answer · " + q.Text}
		}
		schema.Properties[key] = field
	}
	form := acp.NewUnstableCreateElicitationRequestForm(schema)
	form.Form.Message = "Answer questions. Leave a question blank to skip it."
	form.Form.Meta = map[string]any{wire.Namespace + "sessionId": string(a.sid)}
	result, err := a.server.ElicitForm(ctx, form)
	if err != nil {
		return nil, err
	}
	if result.Accept == nil {
		return nil, core.ErrPromptHandled
	}
	answers := map[string]string{}
	for i, q := range b.Questions {
		key := "q" + strconv.Itoa(i)
		value, _ := result.Accept.Content[key].(string)
		if custom, _ := result.Accept.Content[key+".other"].(string); strings.TrimSpace(custom) != "" {
			value = custom
		}
		if strings.TrimSpace(value) != "" {
			answers[q.ID] = value
		}
	}
	return answers, nil
}
