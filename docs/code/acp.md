# Connect an editor with ACP

Clara Code speaks the Agent Client Protocol (ACP) over standard input and output. It can serve an editor or [call another agent](#use-an-external-acp-agent) for delegated work.

## Run Clara Code in an editor

1. [Install the CLI](installation.md) and verify `clara-code --version` in the environment your editor uses.
2. Add an ACP agent with executable `clara-code`, argument `acp` and transport `stdio`. If the editor does not inherit your shell path, supply the full executable path.
3. Open a project and create a session. Ask Clara to locate a function. The editor should receive text and tool updates as the request runs. Cancel through the editor to interrupt it.

The equivalent command is `clara-code acp`. Standard output carries protocol messages. Check standard error for diagnostics and sign-in links.

## Session lifecycle

| Request | When to use it |
| --- | --- |
| `session/new` | Start a conversation in the editor's working directory. |
| `session/list` | Discover stored sessions. Filter by exact working directory and follow `nextCursor` for more. |
| `session/load` | Restore a session and replay its transcript. |
| `session/resume` | Reopen the session in its original directory without replay. |
| `session/prompt` | Supply input and receive streaming updates. |
| `session/cancel` | Interrupt an active request. |

Standard session configuration includes Agent, Plan, model choice and reasoning effort. The optional version 1 `dev.claracode/extensions` capability adds richer history, local setup, input steering and attachments. See [the wire types](../../pkg/appwire).

For [execution steps and output](terminals.md#single-commands-and-execution-steps), advertise `dev.claracode/executionSteps`. Treat `expandSteps` as the initial display state. It defaults to false. Setting `tui.expand_steps = true` enables expansion for live calls and active calls in the latest history snapshot. Completed calls and earlier history stay collapsed. Keep any manual choice and wait for the parent script and sibling calls to finish before collapsing a section. History uses assistant text and delivered user messages to separate sections. Pending inputs stay in the queue.

With version 1, advertise `dev.claracode/pendingSummary: true` to receive `_meta["dev.claracode/pendingSummary"]` on each `session/list` item and `pending` on `_dev.claracode/session/history`. The `plan` flag indicates a proposal awaiting approval. The independent `questions.blocking` and `questions.async` counts represent unresolved groups. Older metadata can return `questions: null`. Open that session and request its latest history to resolve the counts. Listing uses saved metadata and retains the exact working directory filter, ordering and cursor.

`session/list` returns up to 100 sessions per page with a target of 512 KiB of encoded entries. `_dev.claracode/session/history` returns up to 20 turns with a target of 2 MiB of stored transcripts. Both methods return an oversized first item on its own to advance the cursor. Follow the cursor to retrieve the remaining items.

## Large prompts, tool results and replay

Clara's [ACP SDK patch](../../third_party/acp-go-sdk/CLARA.md) lets the JSON-line reader grow on demand for prompts, tool events, history and extension requests and responses. This applies to both the agent and client in Clara. Each complete JSON message must still fit in memory. An editor or an external agent can impose a separate line limit.

Text updates and streamed command output use UTF-8 boundaries with at most 1 MiB of unescaped text per update. This leaves room for JSON escapes on clients using the original SDK. The same page size bounds each `_dev.claracode/session/tool_output` read, and a smaller configured output page takes precedence. Use `nextOffset` to continue reading the same call. A final result with missing bytes or an interrupted stream must be treated as incomplete. Reading saved output never repeats a tool call.

Editors with a fixed JSON-line reader can advertise `dev.claracode/frameChunks: true` in client capability metadata and check the same agent capability. Clara Code then sends agent-to-client messages of 10 MiB or larger as consecutive `_dev.claracode/frame` notifications. Handle these on the transport before normal JSON-RPC dispatch.

1. Decode `params.data` from Base64. Each fragment contains at most 4 MiB of the original UTF-8 JSON line. The byte count includes the final newline.
2. Start at `params.offset = 0`. Require each following offset to match the accumulated byte count and `params.bytes` to stay constant.
3. Once the accumulated count reaches `bytes`, dispatch the reconstructed line once, preserving the original request ID. An offset gap, a new message before completion or a disconnect leaves an incomplete frame. Report the interruption and retrieve saved history or command output without running the command again.

Clara Code advertises this capability when calling another ACP agent. Clients that omit it receive ordinary ACP messages. Such clients need a reader that can fit a complete structured update, including Base64 image data and JSON-escaped arguments.

## Prompt suggestions

Advertise `dev.claracode/extensions` version 1 and `dev.claracode/promptSuggestions` set to true in client capability metadata. Check the same agent capabilities. The local [prompt suggestions setting](configuration.md#terminal-ui) controls generation independently of capability support. Other clients incur no prediction requests.

An eligible `session/prompt` returns without waiting for prediction. A suggestion arrives as a `session/update` of type `session_info_update`. Read the string in `_meta["dev.claracode/promptSuggestion"]` and match the notification's `sessionId` and `_meta["dev.claracode/runId"]` to the prompt response.

To display a waiting indicator, also advertise `dev.claracode/promptSuggestionPending` as true and check the same agent capability. The `end_turn` response includes `_meta["dev.claracode/promptSuggestionPending"]` set to true only when prediction started. The matching update sets it to false and includes `promptSuggestion` only when a draft is available. An empty result or failure ends the wait in the same way. Clients without this capability receive only actual suggestions.

If an update arrives first, keep it until the matching successful response and apply it immediately without starting a wait. Display the matching suffix locally. Accept into the draft and wait for explicit submission. Clear the indicator and discard pending and visible suggestions on cancellation, a new prompt, a model or mode change, or switching, closing or reopening sessions. Ignore late results even if the session ID is reused. A cancelled prediction can end without an update. History replay never generates suggestions.

## Image input

Send standard `image` blocks with `mimeType` and Base64 `data` in `session/prompt`. The agent applies [image budgets](usage.md#image-budgets-and-recovery) to the decoded source bytes per image and the combined normalized bytes per prompt. Malformed Base64 or an exceeded budget returns invalid params (`-32602`) for that request. The connection remains usable.

Image results from `view` and Code Mode use native ACP text and image blocks in script output order. `session/load` restores the completed tool call with its images when both the call and result are present in history.

With the Clara extension, use `_dev.claracode/attachment/import` with an absolute `cwd` and a local `path`. Supply the returned image as a resource link with `uri` set to `clara-attachment:<hash>`, its filename and MIME type, and `_meta["dev.claracode/attachment"]` set to `true`. For images already stored in a turn, `_dev.claracode/session/attachment` reads up to 4 MiB of file bytes per response to leave room for Base64. Pass the returned `next` byte offset until it equals `-1`.

## Clara Cloud and model selection

A direct provider works without Cloud login. Initialization advertises Cloud authentication and logout support. If session creation returns authentication required (`-32000`), call `authenticate` and retry after approval. An editor can send these parameters.

```json
{
  "methodId": "clara-cloud",
  "_meta": {
    "dev.claracode/instance": "https://cloud.example.com",
    "dev.claracode/method": "device-code"
  }
}
```

Both metadata fields are optional. Code reuses the saved instance and any existing login for that instance. Set the method to `browser` or `device-code`, or omit it to use the [terminal environment default](usage.md#using-clara-cloud). The agent reserves standard input and output for ACP. Sign-in links and short codes go to standard error. If the editor cannot supply a missing address or display the instructions, run `clara-code login` on the same host with the same Code data directory, then retry authentication.

Login is shared with the terminal and device process in the same data directory. Authentication alone leaves the device offline. Logout revokes access and stops an active connector. Offline logout clears the credential locally and reports the remote failure.

Treat each model option value as opaque. The `dev.claracode/` metadata includes `provider`, `model`, `contextWindow`, `maxOutputTokens`, `inputModalities` and `images`. Use `session/set_config_option` for session-only changes to `model`, `agent_effort` and `plan_effort`.

| Method | Request and result |
| --- | --- |
| `_dev.claracode/config/get` | Pass an open `sessionId`, or an absolute `cwd` and optionally a persisted `sessionId`. Refreshes the local and Cloud catalogs and returns the active selection, provider labels, context and output token limits, input modalities, effort values and `reasoningLabels`. Optional `theme` and `resources` expose the preferred theme and paths indexed by kind and name, such as `resources.prompts.build`. `cloudLoggedIn`, `cloudProvider`, `cloudError` and `cloudWarning` report availability and fallback. |
| `_dev.claracode/config/setup` | Pass an absolute `cwd` and a `setup` object containing `providerId`, `baseUrl`, `wireApi`, `modelId` and optional `apiKey`, `contextWindow` and `maxOutputTokens`. Saves the initial global provider and model when setup is needed and returns the updated options. |
| `_dev.claracode/config/save` | Pass an open `sessionId` after an explicit user action. Saves its provider, model, Agent effort, Plan effort and runtime mode as user defaults. Returns the saved selection. Project-only providers and mappings cannot be saved. Failure leaves the current session selection in place. |

A Cloud selection follows the current login. If its alias disappears, select another model. A removed reasoning level falls back to the model default. A session with `planModelDefault` set uses the model default independently of the Agent effort. Selecting **Same as Agent** restores inheritance.

Use the [provider and model commands](configuration.md#manage-providers-and-models) for subsequent local edits. A refresh leaves an active request on its original model. A later turn uses the updated mapping. If an entry has been removed, the session can still open for history and reselection.

### Selection changes and activity

Clients advertising `dev.claracode/extensions` version 1 receive a selection change when a new prompt starts with different settings from the previous prompt. The change arrives in `session_info_update` under `_meta["dev.claracode/modelChange"]`. Each change carries the `previous` and `current` selections, the submitted `turnId` and the number of preceding turns in `afterTurn`. At a fork boundary, `afterFork` places a change after the fork divider. The `_dev.claracode/session/history` response includes the page's changes in `modelChanges` in display order.

The `agent_effort` control offers `swarm` and `persistent` alongside `default` and `effort:<level>`. Both special levels use the highest advertised effort for the main agent in Agent and Plan. The main agent chooses the level for each [local subagent](usage.md#delegated-tasks). When either special level is selected, `plan_effort` disappears until an ordinary level is selected. Read the updated options from each response.

The Clara extension advertises `dev.claracode/runtimeMode`. Selection and turn snapshots store `swarm` or `persistent` in `runtimeMode` and preserve ordinary choices in `effort` and `planEffort`. An empty `runtimeMode` selects the ordinary levels.

Session history includes live `activity` while a turn runs. Completed turns retain the same `team` and `runtime` cells. Team cells carry task identity, timing and status. The Clara extension `session/task_history` reads the selected task’s transcript from the local session store. Pass `sessionId` and `taskId` to fetch the latest page. Use the first sequence as `taskBefore` for older records or the last sequence as `taskAfter` for live updates. Pages return events in ascending sequence order. Each event’s `text` contains a JSON task record. Inline records from older sessions remain readable.

## Interactive terminals

With extension version 1, call `_dev.claracode/session/terminal` on an open session. Give each editor view a stable `actor` so that its reads and the agent’s reads advance independently.

```json
{"sessionId":"SESSION","actor":"editor-pane-1","terminal":{"op":"open","rows":30,"cols":96,"wait":"none"}}
```

- Use `list` for `windows`, including each window number, terminal ID, status, opener and current size. For subsequent operations pass a number, name or ID in `window`.
- Display the localized `Terminal N` label when `name` is empty. Use `{"op":"rename","window":1,"name":"build"}` to set a name or send an empty name to clear it.
- Use `read` with `offset: 0` to refill the view, then pass the returned byte position `nextOffset` as `offset` on subsequent reads. Render `output` as a terminal byte stream. Use `capture` for a plain text screen.
- Use `send` with raw `text` or a `keys` array. The latest sender controls `resize` with positive `cols` and `rows`. Each dimension fits a signed 16-bit PTY size. Pass `wait: "none"` for interactive input and consume the response’s output before reading again.
- Stop polling to detach. Use `close` to terminate a window or `restart` to replace an ended shell. A resumed session can attach to a surviving local terminal host.

## Interactive questions

Standard clients receive numbered questions as readable text. A synchronous `clara__question__ask` in a group ends the turn. A group of only `clara__question__ask_async` calls allows work to continue. Plain text prompts remain ordinary input.

With form elicitation, send `/answer` to open the oldest pending group. Cancel to keep it pending. Submit to send the nonblank answers as one message. Skipping everything closes the group without invoking the model.

For native cards, use the following sequence.

1. Advertise `dev.claracode/extensions` version 1 and `dev.claracode/questionGroups: true` in client capability metadata.
2. Read `dev.claracode/questionGroup` in each agent message chunk's `_meta`. Keep the group `id`, `sync` flag and ordered `items`. Treat IDs as opaque.
3. Set `dev.claracode/questionResponse` in `session/prompt` metadata to a value such as `{"id":"msg_a","answers":{"language":"Go"}}`. Omitted item IDs are skipped. During ongoing asynchronous work, send this object as `question` on `_dev.claracode/session/steer`.
4. On `session/load`, render readable answers and restore cards from metadata for open groups.

## Pending input

Clients with `dev.claracode/extensions` version 1 can send `text` and `attachments` to `_dev.claracode/session/steer` with an open `sessionId` and optional `runId`. Use `followUp: true` to wait for the next turn. Acknowledgement means the session saved the input.

Read `_dev.claracode/session/queue` or the live history's `queue`. Both expose `version`, ordered `pending` submissions and `returned` drafts from an explicit stop. To edit, withdraw or claim a returned draft, send `sessionId`, `submissionId` and `queueVersion` to `_dev.claracode/session/withdraw`. Restore the returned `withdrawn` message once. On conflict refresh the queue. Delivered history cells carry `submissionId`, `submissionMode` and `inputTurnId` for matching after reconnection.

## Conversation search and context

Prefix the methods below with `_dev.claracode/`. Pass the `sessionId` of an open session.

| Extension method | Parameters and result |
| --- | --- |
| `session/search` | Pass `search` with `query`, optional `scope` (`current` or `project`), and optional `cursor`. The default scope is `current`. Each matching turn returns one snippet. Pass `next` as `cursor` to continue with the same query and scope. |
| `session/message` | Pass `message.anchor` to read an original message in the open session's project. The response includes the text range, role, kind, coverage and any related question item IDs and attachment references. |
| `session/context` | Returns assembled prompt messages, up to 20 recent history messages, tool schemas, and context estimates. |
| `session/fold` | Retains the latest complete exchange in working context and keeps the saved history available. |
| `session/plan_mode` | Pass `planMode` to save the input mode. Turning it off pauses an active approved plan. |
| `session/discard_plan` | Pass the workflow ID as `runId` to discard the proposal or stop its execution. |

To use `session/search` or `session/message`, keep extension version 1, advertise `dev.claracode/messageHistory: true` in client capability metadata during initialization and check for the same capability in the agent response. Without it both methods return JSON-RPC method not found (`-32601`). Context inspection and folding remain available.

A search match includes `role`, `snippet`, `coverage` and four position fields — `sessionId`, `turnId`, `sequence` and `offset`. Treat the sequence as a stable identifier. The offset counts Unicode code points from zero. To return every occurrence, including repeated matches within one turn, set `search.occurrences` to `true` and pass `nextOccurrence` as `search.after`. Passing `after` selects occurrence mode. Omit `cursor` whenever `after` is present or `occurrences` is true. The case-sensitive query accepts 1–1,024 characters after trimming. Pages contain up to 20 hits.

Copy those four position fields into `message.anchor`. Set the offset to zero for the beginning. Use `message.position.offset`, the length of `message.text` in code points and `message.totalChars` to track coverage. Pages contain up to 8,192 code points to bound rendering and tool output. Send `continue` or `earlier` as the next anchor to read more text. Send `previous` or `next` to walk the selected branch in conversation order without a keyword filter. The outer `sessionId` remains the open session ID, including when the match belongs to another session in the project.

Coverage is `complete` for saved originals, `partial` for unfinished responses, `truncated` for verified legacy cuts and `unknown` when older display text cannot be verified. A search can return `incompleteHistory` even with no hits. Use `questionItemIds` to connect questions and answers. An unavailable attachment keeps its reference with `unavailable: true`.

### Approve or resume a plan

Advertise `dev.claracode/planWorkflow` to receive saved input mode, pending proposal and last approved plan in history. Send the proposal turn ID in `_meta["dev.claracode/approvePlan"]` or the workflow ID in `_meta["dev.claracode/resumePlan"]`. These prompts can omit content blocks.

The approved plan's optional `durationMs` accumulates execution time across runs. The turn that completes the plan records the same total in `planDurationMs`. The turn's own `durationMs` covers only that turn. Older records may omit the plan total.

Set `dev.claracode/planModeAfterApproval` to `true` to keep planning follow-ups or `false` for execution follow-ups. Approval saves the choice and records `Please implement the plan.`. Omitting the option preserves the existing mode and prompt format. Resume a paused plan in either mode.

## Use an external ACP agent

Define a role under `acp_agents` in [the example configuration](../../cmd/clara-code/example/settings.json). Set `connect_timeout_sec` on the role to change its [initialization deadline](configuration.md#mcp-servers). Initialization and session close inherit the tool execution timeout unless the caller supplies an explicit deadline. Parent cancellation still applies. In `codemode` call `await tools.clara__subagent__list({role})` to discover conversations in the current directory. Supply a selected ID as `resume_session_id` to `tools.clara__subagent__spawn` with the same role. Omit the ID to start fresh. Use the returned child name for [follow-ups](usage.md#delegated-tasks).

Discovery and resume depend on capabilities advertised by the external agent. In Go, implement `core.ACPServerConfig.List` and `Resume`. Check capability support with `core.ACPExternal.ListSessions` and `ResumeSession`. See [embedding the runtime](core.md).
