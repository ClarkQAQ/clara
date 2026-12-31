# Cloud Agent modules

The [Cloud entry point](../../cmd/clara-cloud/run.go) creates one `samber/do/v2` injector per server process. [services.Register](../../modules/chat/cloud/services/services.go) provides the shared conversation and delivery services. The selected `cloud.agent` provider adds [execution, inspection and background workers](../../modules/agent/cloud/agent.go). Standalone hosts and tests can use `agent.New` to assemble a separate instance.

Register each service by type. For services built with `do.InvokeStruct`, mark each dependency with `do:""`. Use a constructor for private state such as scheduler maps. The Agent provider binds `FinishStoppedTurn` once both the scheduler and execution service exist. Startup binds delivery and model callbacks before recovery and worker dispatch.

The server owns the database, blob store, container service, SSH activation, admission client and Relay. Each successful acquisition installs its cleanup before the next fallible step. On shutdown, the server stops HTTP and waits for the workers before releasing these resources in reverse order.

## Choose the owner

| Operation | Entry point on `*agent.Service` | Implementation |
| --- | --- | --- |
| Read, start, enqueue or stop a conversation | `Conversations.Get`, `Conversations.Create`, `Conversations.Submit`, `Conversations.Stop` | [conversation](../../modules/chat/cloud) |
| Deliver a channel message | `Conversations.Ensure`, `Conversations.SendChannel` | [resident input](../../modules/chat/cloud/resident.go) |
| Change account settings and project layout | `Preferences.Save`, `Projects.Put`, `Projects.ReorderSidebar` | [preferences](../../modules/settings/cloud/preferences), [projects](../../modules/chat/cloud/projects) |
| Operate hosted terminal windows | `Terminals.Action`, `Terminals.List`, `Terminals.Close` | [terminals](../../modules/chat/cloud/terminals) |
| Search saved conversations and their messages | `Search.Conversations`, `Search.Messages`, `Search.Recall` | [search](../../modules/chat/cloud/search) |
| Inspect the next model request | `Inspection.Context` | [inspection](../../modules/agent/cloud/inspection) |
| Manage automation rules and inbox polling | `Automation.Put`, `Automation.Run`, `Automation.RunIMAP` | [automation](../../modules/automation/cloud) |
| Run ordinary turns, personal turns and periodic checks | `Workers.Run`, `Ticks.Run` | [workers](../../modules/agent/cloud/workers), [tick](../../modules/agent/cloud/tick) |
| Expose configured channels to a device | `Media.Tools`, `Media.Call` | [media](../../modules/media/agent) |

## Follow a turn

1. Conversation mutations run under the account and conversation locks. A submission, its plan binding and any pending question answer share a transaction. Wake workers after commit.
2. The [scheduler](../../modules/chat/cloud/scheduler) tracks account and process quotas, conversation exclusion and stopping turns. It keeps the [identity](../../modules/chat/cloud/turn/run.go) of a turn. Execution owns the model, tool sessions, workspace and temporary resources.
3. [Execution](../../modules/agent/cloud/execution) prepares the request, streams the model and commits progress. [Checkpoint state](../../modules/chat/cloud/checkpoint) carries the durable history, tool receipts and continuation data. A background tick checks that its own run is still active before returning without changing foreground context.
4. On restart, recover outstanding context operations and stopping turns before starting workers. Check persisted effects and receipts before resuming a script. A command with an uncertain outcome stays interrupted. The scheduler only releases an occupied conversation after its worker exits.

## Change a tool

Start with the [shared catalog](../../pkg/tool/catalog/catalog.go) and the [Go SDK package map](../code/core.md#tool-packages). The model sees seven direct tools, `read`, `view`, `write`, `edit`, `shell`, `codemode` and `handoff`. The other 88 fixed tools run through Code Mode. Dynamic MCP names come from connected servers.

Cloud adapters live under the owning [module](../modules.md) in its `agent/` directory. Keep parameters, handlers, tool-specific recovery and tests with the owning group. For instance, [library](../../modules/storage/agent) selects file and trash operations for main and child tasks. [Reminder recovery](../../modules/calendar/agent/recovery.go) looks up a committed mutation using the original call identity. Prompts and checkpoints import [message identifiers](../../modules/channels/agent/contract) independently of the message handlers.

[Tool assembly](../../modules/agent/cloud/toolset) is shared by live execution and context inspection. The [child factory](../../modules/agent/agent/subagent/subagent_factory.go) applies role and plan permissions. Use [agenttest](../../modules/agent/cloud/agenttest) for tests that need the assembled host. Place RPC tests that import the server under [internal/server](../../internal/server).

Run the affected group and the exposure checks from the repository root.

```sh
go test ./modules/storage/agent ./modules/agent/cloud/toolset ./modules/agent/cloud/inspection
go test -race ./modules/chat/cloud/scheduler ./modules/agent/cloud/recovery ./modules/chat/cloud/terminals
```
