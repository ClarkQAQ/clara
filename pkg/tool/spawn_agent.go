package tool

import (
	"clara/pkg/core"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

func taskResult(value any, err error) (Result, error) {
	if err != nil {
		return Result{}, err
	}
	raw, err := json.Marshal(value)
	result := TextResult(string(raw))
	if info, ok := value.(TaskInfo); ok {
		result.Paged = info.paged
	}
	return result, err
}

// Both delegation tools expose the same contract as direct TaskScope.Spawn.
const taskInputSchema = `{
 "type":"object",
 "properties":{
  "task_name":{"type":"string","pattern":"^[a-z0-9_]{1,100}$","minLength":1,"maxLength":100,"description":"Unique task name in this parent scope: lowercase ASCII letters, digits and underscores only, 1-100 characters. Example: repo_survey. Hyphens, spaces and uppercase are invalid."},
  "display_name":{"type":"string","description":"Short human-readable responsibility, e.g. Backend."},
  "role":{"type":"string","minLength":1,"pattern":"\\S","description":"Required host-supported role. Use a role advertised by the host; roles and tool permissions are host-specific."},
  "message":{"type":"string","minLength":1,"pattern":"\\S","description":"Required self-contained task brief. Include objective, paths, boundaries and expected result. Whitespace-only is invalid."},
  "sources":{"type":"array","description":"Selected visible messages from this conversation, in chronological order. Mark proposals and unanswered questions separately from explicit user decisions and later corrections.","items":{"type":"object","properties":{"message":{"type":"string","description":"Cloud #42 or Code turnId:sequence from message_search."},"kind":{"type":"string","enum":["proposal","decision","correction","question"]}},"required":["message","kind"],"additionalProperties":false}},
  "acceptance":{"type":"array","description":"Concrete deliverable criteria. Inspect the returned work and record a review with wait_agent.","items":{"type":"string","minLength":1}},
  "model":{"type":"string","description":"Optional host model override. Omit to use the host default; only override when explicitly requested or instructed."},
  "reasoning":{"type":"string","description":"Optional reasoning effort override, using a level supported by the selected model. Omit to use the host default."},
  "fork_history":{"type":"boolean","default":false,"description":"Copy parent conversation when true; default false starts without parent conversation. Always supply a complete message. Does not copy tools, permissions or live processes. External ACP agents do not support this override."},
  "resume_session_id":{"type":"string","minLength":1,"maxLength":4096,"pattern":"\\S","description":"Only for a configured external ACP role. Explicitly continue this remote session before sending message. Use its exact sessionId from list_acp_sessions or the user."}
 },
 "required":["task_name","role","message"],
 "additionalProperties":false
}`

func taskDefinition(name, description string) Definition {
	return Definition{Name: name, Description: description, InputSchema: json.RawMessage(taskInputSchema), Effects: []Effect{EffectState}}
}

func SpawnAgent(backend TaskBackend) Tool {
	return Func(taskDefinition("spawn_agent", "Start an asynchronous delegated task after delegation is authorized. task_name must match ^[a-z0-9_]{1,100}$, for example repo_survey. Provide a host-supported role and a complete message. Returns a task id and status, not a finished result; use wait_agent with target set to that id."),
		func(ctx context.Context, spec TaskSpec) (Result, error) {
			if err := validateTaskSpec(spec); err != nil {
				return Result{}, err
			}
			return taskResult(backend.Spawn(ctx, spec))
		})
}

func RunTask(backend TaskBackend) Tool {
	definition := taskDefinition("subagent_task", "Start one focused delegated task and wait for its result within the configured task wait interval. Same arguments as spawn_agent: task_name uses lowercase letters, digits and underscores only; role and a complete message are required. Does not close the child. If waiting times out, use list_agents to find the existing child and wait_agent; do not spawn the same task again.")
	definition.TaskWait = true
	return Func(definition,
		func(ctx context.Context, spec TaskSpec) (Result, error) {
			if err := validateTaskSpec(spec); err != nil {
				return Result{}, err
			}
			info, err := backend.Spawn(ctx, spec)
			if err != nil {
				return Result{}, err
			}
			return waitTask(ctx, backend, info.ID, 0)
		})
}

func waitTask(ctx context.Context, backend TaskBackend, target string, timeout time.Duration) (Result, error) {
	wait := core.ToolLimitsFrom(ctx).TaskWait
	if timeout > 0 {
		wait = min(wait, timeout)
	}
	info, err := backend.Wait(ctx, target, wait)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return TextResult(fmt.Sprintf("Wait ended after %s. Continue with wait_agent for %q. The wait did not cancel the task.", wait, target)), nil
	}
	return taskResult(info, err)
}
