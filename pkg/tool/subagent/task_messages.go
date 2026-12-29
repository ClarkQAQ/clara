package subagent

import (
	"context"
	"time"

	"clara/pkg/tool"
)

type Target struct {
	Target string `json:"target" minLength:"1" description:"Subagent name or conversation ID."`
}

func WaitAgent(backend Backend) tool.Tool {
	return tool.Func(tool.Definition{Name: subagentPrefix + "wait", OutputSchema: tool.UnionSchema(tool.ResultSchema[Info](), tool.TextSchema()), Description: "Wait for a task or review a report. Omit target to wait for the next local message or completion. Timeout returns text and leaves the task running.", Effects: []tool.Effect{tool.EffectState}, TaskWait: true},
		func(ctx context.Context, input struct {
			Target    string  `json:"target,omitempty" description:"Subagent name or conversation ID."`
			Review    *Review `json:"review,omitempty" description:"Requires target. Review the current pending report instead of waiting."`
			TimeoutMS int     `json:"timeout_ms,omitempty" description:"Shorten the configured wait in milliseconds. Nonpositive values use the default. Ignored for review."`
		}) (tool.Result, error) {
			if input.Review != nil {
				if input.Target == "" {
					return tool.ErrorResult("Review requires an existing child target."), nil
				}
				reviewer, ok := backend.(Reviewer)
				if !ok {
					return tool.ErrorResult("This backend does not support review."), nil
				}
				return taskResult(reviewer.Review(ctx, input.Target, *input.Review))
			}
			return waitTask(ctx, backend, input.Target, time.Duration(input.TimeoutMS)*time.Millisecond)
		})
}

func CloseAgent(backend Backend) tool.Tool {
	return taskAction(subagentPrefix+"close", "Close a subagent and its descendants by name or conversation ID. Collect its result first. Closing releases the session and prevents further messages.", backend.CloseTask)
}
func taskAction(name, description string, run func(context.Context, string) error) tool.Tool {
	return tool.Func(tool.Definition{Name: name, Description: description, OutputSchema: tool.TextSchema(), Effects: []tool.Effect{tool.EffectState}},
		func(ctx context.Context, input Target) (tool.Result, error) {
			if err := run(ctx, input.Target); err != nil {
				return tool.Result{}, err
			}
			return tool.TextResult("Task updated."), nil
		})
}
