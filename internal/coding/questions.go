package coding

import (
	"context"

	session "clara/internal/store/code"
	wire "clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func FormQuestions(batch tool.QuestionBatch) wire.QuestionSet {
	form := wire.QuestionSet{ID: batch.ID, Sync: batch.Sync}
	for _, q := range batch.Questions {
		item := wire.Question{ID: q.ID, ItemID: q.ItemID, Text: q.Text, Header: q.Header, Recommended: q.Recommended}
		for i, label := range q.Options {
			option := wire.QuestionOption{Label: label}
			if i < len(q.OptionDescriptions) {
				option.Description = q.OptionDescriptions[i]
			}
			item.Options = append(item.Options, option)
		}
		form.Items = append(form.Items, item)
	}
	return form
}

func (c *Conversation) answerCall(ctx context.Context, mode prompt.Mode, pending session.PendingQuestion, message model.Message) (context.Context, core.AgentStreamCall, error) {
	var call core.AgentStreamCall
	if plan := c.Store.Meta().Plan; pending.PlanID != "" && plan.Unfinished() && plan.ID == pending.PlanID {
		execution, err := planExecution(ctx, c.Store, pending.PlanID, false)
		if err != nil {
			return ctx, call, err
		}
		ctx = session.WithPlanExecution(ctx, execution.PlanExecution)
		call = c.call(prompt.Execute, false, execution)
	} else {
		if mode == prompt.Plan {
			ctx = session.WithPlanning(ctx)
		}
		call = c.Call(mode, false)
	}
	call.Messages = []model.Message{message}
	return ctx, call, nil
}

func (c *Conversation) StartAnswer(ctx context.Context, mode prompt.Mode, pending session.PendingQuestion, message model.Message) (*core.Run, error) {
	c.startMu.Lock()
	defer c.startMu.Unlock()
	if err := c.ensureModel(ctx); err != nil {
		return nil, err
	}
	ctx, call, err := c.answerCall(ctx, mode, pending, message)
	if err != nil {
		return nil, err
	}
	if _, tracked := session.PlanExecutionFrom(ctx); tracked {
		mode = prompt.Execute
	}
	if err := c.compactRunHistory(ctx, mode); err != nil {
		return nil, err
	}
	return c.startRun(ctx, call, true)
}
