# ACP integration

## Run Clara Code in an editor

In an ACP-compatible editor, configure `clara-code acp` as the stdio agent command. It supports session creation, discovery, loading, and resuming, along with prompting, streaming updates, and cancellation.

`session/list` lists persisted sessions in the Clara data directory, optionally filtered to an exact working directory. Pass the returned `nextCursor` to fetch the next page. `session/load` replays history. `session/resume` restores the original session in its working directory without replaying it.

Clara exposes Agent, Plan, Git review, model selection, runtime mode and reasoning effort through ACP session configuration options. Local clients may opt in to the versioned `dev.claracode/extensions` capability for rich transcript pages, input steering, local setup, attachments, and diff pages. See [pkg/appwire](../../pkg/appwire) for the Go request and response types.

### Clara Cloud and model selection

The agent advertises the `clara-cloud` method and logout capability during initialization. Local providers work without signing in. If no model is configured, a new session can return ACP authentication required (`-32000`). Call `authenticate` with `{"methodId":"clara-cloud"}` and retry. To switch instances, supply the Cloud origin in `_meta["dev.claracode/instance"]`. A browser handles approval and the agent writes a fallback link to stderr. Standard output carries ACP messages only.

The terminal, CLI, ACP and foreground device process share one login per Clara Code data directory. Authentication leaves the device offline. Calling `logout` revokes that login and disconnects any active device using it. An offline logout clears the local credential and reports the remote failure.

Each model option identifies one provider and a complete alias. Treat its option value as opaque. The `dev.claracode/` metadata fields include `provider`, `model`, `contextWindow`, `maxOutputTokens`, `inputModalities` and `images`. Use `session/set_config_option` for session-only changes to `model`, `agent_effort`, `plan_effort` and `runtime_mode`. Choosing a model and saving a default are separate operations.

Clients advertising `dev.claracode/extensions` version 1 receive a selection change when a new prompt starts with different settings from the previous prompt. The change arrives in `session_info_update` under `_meta["dev.claracode/modelChange"]`. Each change carries the `previous` and `current` selections, the submitted `turnId` and the number of preceding turns in `afterTurn`. At a fork boundary, `afterFork` places a change after the fork divider. The `_dev.claracode/session/history` response includes the page's changes in `modelChanges` in display order.

These clients can use two additional methods.

| Method | Request and result |
| --- | --- |
| `_dev.claracode/config/get` | Pass an open `sessionId`, or an absolute `cwd` and optionally a persisted `sessionId`. Refreshes the Cloud catalog and returns the active selection, provider labels, context and output token limits, input modalities, effort values and `reasoningLabels`. `cloudLoggedIn`, `cloudProvider`, `cloudError` and `cloudWarning` report availability and fallback. |
| `_dev.claracode/config/save` | Pass an open `sessionId` after an explicit user action. Saves its provider, model, Agent effort, Plan effort and runtime mode as user defaults. Returns the saved selection. Project-only providers and mappings cannot be saved. Failure leaves the current session selection in place. |

A Cloud selection follows the current login. If its alias disappears, select another model. A removed reasoning level falls back to the model default. A session with `planModelDefault` set uses the model default independently of the Agent effort. Selecting **Same as Agent** restores inheritance.

### Interactive questions

All clients receive readable questions and numbered options. Both question tools return immediately. A group with any `request_user_input` call ends the current turn. A group containing only `request_user_input_async` calls lets work continue. Plain text replies remain ordinary prompts.

Clients with form elicitation can send `/answer` as a prompt to open the oldest pending group. Canceling leaves it available. Submitting closes the group, skips blank items and sends the answered items together as one user message. Skipping everything ends the command without calling the model.

For native cards, advertise `dev.claracode/extensions` version 1 and `dev.claracode/questionGroups` set to `true` in client capability metadata. Read `dev.claracode/questionGroup` from the agent message chunk's `_meta`. Its `id`, `sync` and ordered `items` identify the group. Send `dev.claracode/questionResponse` in `session/prompt` metadata with the group ID and answers keyed by the supplied item `id`. Treat IDs as opaque. For example, the response value can be `{"id":"msg_a","answers":{"language":"Go"}}`. During an active asynchronous turn, send the same object as `question` on `_dev.claracode/session/steer`. Omitted items are skipped. `session/load` replays readable answers and supplies card metadata for groups that are still open.

### Conversation search and context

Clara extension methods use the `_dev.claracode/` prefix on the wire. These methods take the `sessionId` of an open session.

| Extension method | Parameters and result |
| --- | --- |
| `session/search` | Pass `search` with `query`, optional `scope` (`current` or `project`), and optional `cursor`. The default scope is `current`. The result returns matching transcript snippets and an optional `next` cursor for the same query. |
| `session/context` | Returns assembled prompt messages, up to 20 recent history messages, tool schemas, and context estimates. |
| `session/fold` | Retains the latest complete exchange in working context and keeps the saved history available. |
| `session/plan_mode` | Pass `planMode` to save the input mode. Turning it off pauses an active approved plan. |
| `session/discard_plan` | Pass the workflow ID as `runId` to discard the proposal or stop its execution. |

Clients can also advertise `dev.claracode/planWorkflow` for the persisted plan workflow. The history response includes the input mode on the session, the pending proposal, and the last approved plan if they exist. Submit an ACP prompt with `dev.claracode/approvePlan` set to the proposal turn ID or `dev.claracode/resumePlan` set to the workflow ID in `_meta`. The prompt may omit content blocks for these actions. Standard ACP clients keep their session mode selection and can send ordinary prompts without the extension.

With `dev.claracode/approvePlan`, set `dev.claracode/planModeAfterApproval` to `false` for execution follow-ups or `true` for planning follow-ups. Approval saves this choice when execution starts and records the short command `Please implement the plan.` in the transcript. Omit the field to preserve the existing mode and prompt format. A paused plan can resume in either mode.

## Use an external ACP agent

Configure an external ACP role using the [configuration example](../../cmd/clara-code/config.example.toml). Clara can call `list_acp_sessions` with that role to discover sessions in the current working directory. Pass a returned `sessionId` as `resume_session_id` to `spawn_agent` or `subagent_task` with the same role. The tool sends the task brief to that session and returns a Clara task ID for follow-ups. Omitting `resume_session_id` starts a new session. Discovery and resuming require the corresponding capabilities from the external agent. See [Delegated tasks](usage.md#delegated-tasks) for task controls.

## Integrate from Go

Go hosts can opt into session discovery and resuming through the `core.ACPServerConfig.List` and `Resume` callbacks. `core.ACPExternal.ListSessions` and `ResumeSession` check the negotiated capabilities before sending requests. See [Public Go Packages](core.md) for general host assembly.

## Runtime selection and activity

The `runtime_mode` session option accepts `standard`, `ultra` and `persistent`. The Clara extension advertises `dev.claracode/runtimeMode`. Selection and turn snapshots store `runtimeMode` independently of `effort` and `planEffort`. An empty value represents standard execution.

Session history includes live `activity` while a turn runs. Completed turns retain the same `team` and `runtime` cells. Team cells carry task identity, timing and status. The Clara extension `session/task_history` reads the selected task’s transcript from the local session store. Pass `sessionId` and `taskId` to fetch the latest page. Use the first sequence as `taskBefore` for older records or the last sequence as `taskAfter` for live updates. Pages return events in ascending sequence order. Each event’s `text` contains a JSON task record. Inline records from older sessions remain readable.
