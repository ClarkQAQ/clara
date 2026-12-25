package tool

import (
	"context"
	"time"
)

type TaskTarget struct {
	Target string `json:"target" jsonschema:"Task id returned by spawn_agent or list_agents; local tasks also accept their name in this parent scope."`
}

func SendMessage(backend TaskBackend) Tool  { return sendTaskTool(backend, "send_message", false) }
func FollowupTask(backend TaskBackend) Tool { return sendTaskTool(backend, "followup_task", true) }

func sendTaskTool(backend TaskBackend, name string, follow bool) Tool {
	description := "Steer a running child by id, message a running sibling by absolute path or send findings to parent with target parent. External ACP steers are queued as follow-ups. Does not restart a finished child; use followup_task for that."
	if follow {
		description = "Queue a follow-up for a running child or start another turn on a finished child. target is the existing task id; do not spawn a duplicate. Unavailable after close_agent."
	}
	return Func(Definition{Name: name, Description: description, Effects: []Effect{EffectState}},
		func(ctx context.Context, input taskInstruction) (Result, error) {
			ctx = context.WithValue(ctx, instructionKey{}, input)
			if err := backend.Send(ctx, input.Target, input.Message, follow); err != nil {
				return Result{}, err
			}
			return TextResult("Message accepted."), nil
		})
}

func WaitAgent(backend TaskBackend) Tool {
	return Func(Definition{Name: "wait_agent", Description: "Wait for an existing task id to finish. Omit target to receive the next local message or completion. Use timeout_ms to request a shorter wait than the configured interval. Timeout cancels this wait only, not the child; use list_agents and wait again rather than spawning a duplicate.", Effects: []Effect{EffectState}, TaskWait: true},
		func(ctx context.Context, input struct {
			Target    string      `json:"target,omitempty" jsonschema:"Existing task id returned by spawn_agent or list_agents; local tasks also accept their name."`
			Review    *TaskReview `json:"review,omitempty" description:"Check the exact report after inspecting files and test results. Submit all criteria in order."`
			TimeoutMS int         `json:"timeout_ms,omitempty" jsonschema:"Optional shorter wait in milliseconds. The task continues on timeout."`
		}) (Result, error) {
			if input.Review != nil {
				reviewer, ok := backend.(TaskReviewer)
				if !ok || input.Target == "" {
					return ErrorResult("Review requires an existing child target."), nil
				}
				return taskResult(reviewer.Review(ctx, input.Target, *input.Review))
			}
			return waitTask(ctx, backend, input.Target, time.Duration(input.TimeoutMS)*time.Millisecond)
		})
}

func InterruptAgent(backend TaskBackend) Tool {
	return taskAction("interrupt_agent", "Cancel the active turn of an existing task id, retaining its session for followup_task. Does not close the child.", backend.Interrupt)
}
func CloseAgent(backend TaskBackend) Tool {
	return taskAction("close_agent", "Cancel and close an existing task id and its descendants. Collect its result first; this releases the session and prevents followup_task.", backend.CloseTask)
}
func ListAgents(backend TaskBackend) Tool {
	return Func(Definition{Name: "list_agents", Description: "List tasks owned by the current Agent, including ids, names, statuses and collected results. Use this to find an existing child after a wait timeout.", Effects: []Effect{EffectRead}, ParallelSafe: true},
		func(ctx context.Context, _ struct{}) (Result, error) { return taskResult(backend.List(ctx)) })
}
func taskAction(name, description string, run func(context.Context, string) error) Tool {
	return Func(Definition{Name: name, Description: description, Effects: []Effect{EffectState}},
		func(ctx context.Context, input TaskTarget) (Result, error) {
			if err := run(ctx, input.Target); err != nil {
				return Result{}, err
			}
			return TextResult("Task updated."), nil
		})
}
