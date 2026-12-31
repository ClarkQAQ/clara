# Cloud Agent modules

The [Cloud entry point](../../cmd/clara-cloud/run.go) creates one `samber/do/v2` injector per server process. [agent.Register](../../internal/agent/agent.go) registers the services used by RPC, channel delivery, automation and background workers. They share the same `*agent.Service`. Standalone hosts and tests can use `agent.New` to assemble a separate instance.

Register each service by type. For services built with `do.InvokeStruct`, mark each dependency with `do:""`. Use a constructor for private state such as scheduler maps. The Agent provider binds `FinishStoppedTurn` once both the scheduler and execution service exist. Startup binds delivery and model callbacks before recovery and worker dispatch.

The server owns the database, blob store, container service, SSH activation, admission client and Relay. Each successful acquisition installs its cleanup before the next fallible step. On shutdown, the server stops HTTP and waits for the workers before releasing these resources in reverse order.

## Choose the owner

| Operation | Entry point on `*agent.Service` | Implementation |
| --- | --- | --- |
| Read, start, enqueue or stop a conversation | `Conversations.Get`, `Conversations.Create`, `Conversations.Submit`, `Conversations.Stop` | [conversation](../../internal/agent/conversation) |
| Deliver a channel message | `Conversations.Ensure`, `Conversations.SendChannel` | [resident input](../../internal/agent/conversation/resident.go) |
| Change account settings and project layout | `Preferences.Save`, `Projects.Put`, `Projects.ReorderSidebar` | [preferences](../../internal/agent/preferences), [projects](../../internal/agent/projects) |
| Operate hosted terminal windows | `Terminals.Action`, `Terminals.List`, `Terminals.Close` | [terminals](../../internal/agent/terminals) |
| Search saved conversations and their messages | `Search.Conversations`, `Search.Messages`, `Search.Recall` | [search](../../internal/agent/search) |
| Inspect the next model request | `Inspection.Context` | [inspection](../../internal/agent/inspection) |
| Manage automation rules and inbox polling | `Automation.Put`, `Automation.Run`, `Automation.RunIMAP` | [automation](../../internal/agent/automation) |
| Run ordinary turns, personal turns and periodic checks | `Workers.Run`, `Ticks.Run` | [workers](../../internal/agent/workers), [tick](../../internal/agent/tick) |
| Expose configured channels to a device | `Media.Tools`, `Media.Call` | [media](../../internal/agent/media) |

## Follow a turn

1. Conversation mutations run under the account and conversation locks. A submission, its plan binding and any pending question answer share a transaction. Wake workers after commit.
2. The [scheduler](../../internal/agent/scheduler) tracks account and process quotas, conversation exclusion and stopping turns. It keeps the [identity](../../internal/agent/turn/run.go) of a turn. Execution owns the model, tool sessions, workspace and temporary resources.
3. [Execution](../../internal/agent/execution) prepares the request, streams the model and commits progress. [Checkpoint state](../../internal/agent/checkpoint) carries the durable history, tool receipts and continuation data. A background tick checks that its own run is still active before returning without changing foreground context.
4. On restart, recover outstanding context operations and stopping turns before starting workers. Check persisted effects and receipts before resuming a script. A command with an uncertain outcome stays interrupted. The scheduler only releases an occupied conversation after its worker exits.

## Change a tool

Start with the [shared catalog](../../pkg/tool/catalog/catalog.go) and the [Go SDK package map](../code/core.md#tool-packages). The model sees seven direct tools, `read`, `view`, `write`, `edit`, `shell`, `codemode` and `handoff`. The other 88 fixed tools run through Code Mode. Dynamic MCP names come from connected servers.

Cloud adapters live under [tools](../../internal/agent/tools). Keep parameters, handlers, tool-specific recovery and tests with the owning group. For instance, [library](../../internal/agent/tools/library) selects file and trash operations for main and child tasks. [Reminder recovery](../../internal/agent/tools/reminder/recovery.go) looks up a committed mutation using the original call identity. Prompts and checkpoints import [message identifiers](../../internal/agent/tools/messaging/contract) independently of the message handlers.

[Tool assembly](../../internal/agent/toolset) is shared by live execution and context inspection. The [child factory](../../internal/agent/tools/subagent/subagent_factory.go) applies role and plan permissions. Use [agenttest](../../internal/agent/agenttest) for tests that need the assembled host. Place RPC tests that import the server under [internal/server](../../internal/server).

Run the affected group and the exposure checks from the repository root.

```sh
go test ./internal/agent/tools/library ./internal/agent/toolset ./internal/agent/inspection
go test -race ./internal/agent/scheduler ./internal/agent/recovery ./internal/agent/terminals
```
