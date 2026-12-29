# How Cloud agents work

Use this reference when building a client or debugging a run. For the controls in the browser, see [Using Cloud](usage.md).

| | Conversation agent | Personal agent |
| --- | --- | --- |
| Entry point | An ordinary or temporary chat, including a project | The account's personal chat, a linked channel, an event or a heartbeat |
| Instructions | Coding base prompt and the conversation `AGENTS.md` | Assistant, companion and management prompts and a separate `AGENTS.md` |
| Planning | Propose a plan and wait for approval | Track work with `get_plan` and `update_plan`, coordinate ordinary chats with `manage_conversations` |
| Output | Stream a reply | Call `message_send` for each delivery |
| Recovery | Branch checkpoints | Persistent context between runs, recovery checkpoint released on completion |

Each scheduler starts its own runs. The two agents share the account's models, file access and quotas. The personal agent calls a model when input arrives or a background check is due.

In ordinary chats, `channel` identifies the source of a message. The conversation agent replies in assistant text. Its `send_message` tool coordinates agent tasks using `target` and `message`. Only the personal agent can use `message_send` for delivery to a channel. Naming a tool in either custom instructions file does not grant access to it.

## Tools and execution details

Cloud enables all [tool groups](../code/tool-groups.md) available to the current role and task. This also applies to resumed work and child tasks. Older account and conversation settings that disabled groups have no effect.

Under **Settings → Personalization**, **Expand execution while running** controls whether the active group opens automatically in ordinary chats. The optional `appearance.expandExecution` defaults to false. Theme imports and appearance resets preserve this preference. Finished groups start collapsed. Manual choices apply to the selected group or step. The personal chat hides execution groups regardless of this preference.

`GetToolCallDetails` reads running commands and saved results with the same UTF-8 byte cursor. Start at offset zero and advance by `nextOffset`. While status is `running`, `hasMore` only describes the current snapshot. More output may arrive after the last page. Match live chunks by call sequence and byte offset, and read any missing range before appending newer output. A finished call can be inspected without rerunning it.

## Choosing a model for a child

In Code Mode, use [the subagent tools](../code/core.md#code-mode-subagents) to list children, send follow-ups and collect structured answers. The parent can change the model, reasoning level, working folder or granted tools for the next request. Child records survive a conversation restart. The first explicit follow-up reopens the saved history.

Both parents can call `list_models` to see allowed aliases, display names, reasoning levels and the default. A child cannot list the catalog. Settings on `tools.clara__subagent__spawn` carry over to follow-ups. Use `tools.clara__subagent__update` with `reasoning` to adjust the level or `reasoning: null` to clear the override. Open a child's activity to see its model and recorded reasoning level.

Swarm and Persistent raise only the main agent to the highest supported reasoning level during planning and execution. The main agent chooses a supported `reasoning` level per child based on its assignment. The automatic Persistent verifier and background title generation use the turn's ordinary effort. If no effort is set, the provider chooses.

Child selection follows the same rules in every mode.

| Fields supplied | Child selection |
| --- | --- |
| Neither | Conversation model and saved ordinary reasoning level |
| `reasoning` | Parent's model with the requested level |
| `model` | Selected model's default level |
| Both | Requested model and level |

An unavailable model or unsupported level fails the tool call before the child starts. In [Plan mode](usage.md#plan-mode), researchers and PDF agents inherit the mode. Each starts in the parent's current directory and tracks subsequent changes independently. The main agent's `pwd` updates the conversation directory. Both modes advertise the same tools. During planning, dispatch blocks dedicated write and publication tools and the instructions restrict shell use to investigation.

## Collecting decisions

In ordinary chats, both question tools run in Code Mode and take an ordered `questions` array. Each item has an `id` unique in the call, `text` and optional `options`. The UI groups all successful calls in a model response on one card.

- `await tools.request_user_input({questions})` pauses the script and ends the turn. Later non-question actions in that response are skipped. Answering resumes the saved script with an array of answers and resumes the originating plan if it is still paused.
- `await tools.request_user_input_async({questions})` returns a receipt with `status` and `question_id`. The agent can continue working. The reply joins a turn that accepts input or starts a new one.

The timeline shows one user message quoting each answered question in order. The model receives one `<send_user_message_question_reply>` block with a JSON array of `questionItemId`, `question` and `answer` values. Each `questionItemId` encodes the tool name, receipt ID and original zero-based index within that call. Skipping items preserves the other indices. Ordinary messages keep their original text.

## Delegating work to an ordinary chat

From the personal agent, find ordinary chats on the same account with `manage_conversations({action: "list"})`. Create one with `clara__session__make`. Use `clara__session__configure` for model or runtime changes and `clara__session__archive` to archive an idle chat. The management tool also handles queues, plans, renaming, pinning, restoration and deletion.

Project actions live under `clara__project`. Use `clara__instructions__read` and `clara__instructions__write` for a project's AGENTS.md and its revision. Inspect each method with `api()` and call it under `tools` in Code Mode.

1. Use `clara__agent_to_agent__send` with `mode=queue` (default) or `mode=steer` for a running turn. Save `dispatch_id`, `message_id`, status and the assigned `turn_id`. Delegated messages show the personal agent's current name. The public send API cannot set that identity.
2. Call `clara__session__config` independently of timeline pagination, even after completion. A finished turn may still need input.
3. For each group in `pending_questions`, check `can_answer`. Pass its `turn_id` and `sequence` as `question_sequence` to `clara__agent_to_agent__answer`. Blocking questions release the slot and notify the delegating agent. Asynchronous questions stay available in the original conversation.
4. A `pending_plan` blocks the queue. Pass its `message_id` to `approve_plan`, `revise_plan` (with changes in `text`) or `discard_plan`. The `plan` field lists the latest approved plan's state, summary and available `actions`. When no proposal takes precedence, resume paused or blocked work with `resume_plan` or discard it.
5. If the requested revision is already queued, call `change_queue` with `queue_action=steer`, the existing message ID and current queue version. This delivers the item once.

Receipts and callbacks identify a blocking proposal. A later proposal triggers one `waiting_for_plan` notice unless the result callback already includes it. Completion, failure, stop, interruption with an unknown outcome and cancellation each produce a deduplicated internal callback. Result snapshots survive deletion of the destination chat.

The personal agent processes callbacks when active, within quota and free of pending confirmations. It can decide on the user's behalf when authorized. An unknown outcome still requires confirmation. Stopping an execution cancels unread delegations associated with it and pauses unrelated queued messages. Withdrawing or clearing items, archiving the chat or deleting it cancels the corresponding delegations and emits callbacks.

## Reviewing a delegated result

The personal agent can include ordered `sources` and `acceptance` in a `clara__agent_to_agent__send` assignment. Each source selects a visible message in the sending conversation, for example `{"message":"#42","kind":"decision"}`. Proposals and questions remain distinct from user decisions and corrections. The dispatch records the original quotes, goal, target project and criteria. Its target message ID identifies delivery to the worker. To revise one assignment, send to the same conversation with `supersedes` set to its dispatch ID. The replacement inherits the prior quotes and any criteria left unchanged. The worker receives the revision in its input. Read status records consumption of that input.

A terminal callback carries a separate `report_id` for each dispatch and continuation. Long answers retain their ending in the callback summary. Use `clara__review__report` with that ID for checks, attachment availability, receipt states and the original answer's `output_ref`. Continue with `read_output` at the returned UTF-8 byte offset. The snapshot can outlive the target conversation. Clearing personal messages removes this access and its reviews.

Use `clara__review__list` to find unfinished judgments. A reviewer compares each criterion with its sources and the latest instructions. File, format and test checks cite a unique host tool call observed after the worker received that assignment or after the latest input in the reviewer’s turn. Older checkpoints without the assignment boundary require independent verification. A completed command or successful read establishes the tool outcome. The reviewer judges whether it proves the criterion. Record the ordered checks with `clara__review__submit`. A `needs_work` verdict identifies failed or unchecked items. Send a repair with both `supersedes` and `rework` (the report ID). A retry of the original call returns the dispatch receipt. A second repair for that version is rejected. New user or channel input reopens an unsent verdict for review. Earlier checks cannot authorize delivery until the reviewer reconciles that input. An interrupted reviewer can resume from the outstanding review without replaying the worker's effects.

Supply `report_ids` on `message_send` to link a combined message to its reports. A `result` requires completed work and any requested checks to pass. An `attention` message can ask about unresolved issues. Each destination and purpose has its own receipt. Read the current state with `clara__review__report`. A user-confirmed receipt is distinct from platform delivery. Temporary in-process children end with their owner. After interruption, check the available evidence before resuming work.

## Delivering a personal reply

Use `channel_list` to discover destinations and their `attachment_types`. Each `message_send(channel, text?, attachments?, reply_to?)` sends a separate message. Use `reply_to` to choose a message on that channel. Send plain text for conversation and attachments such as `{"path":"report.pdf","type":"file"}` for formatted work. Acknowledged external sends report `delivered_types`. Check an unknown delivery before retrying.

Only explicit sends reach the user. The runtime persists and deduplicates each one. After user or channel input, a text-only result triggers one private reminder to send the message. A second such result fails the run. Internal events and deliberately empty replies may stay silent. Recovery preserves this state and skips completed sends. Web chat aggregates delivery status across channels. Unidentified older messages show an unknown source.

The personal timeline uses `GetClara`, `SendClaraMessage`, `GetClaraTimeline`, `WatchClara`, `StopClaraRun`, `ControlClara` and `RewriteClaraContext`. Earlier RPCs remain available.

### Profile and expressions

Every model step reads the current personal agent name. A `profile.name_changed` event can trigger a short acknowledgment. The default avatar accepts `face_expression` with `gentle`, `happy`, `shy`, `surprised`, `wink`, `concerned`, `love`, `affirm`, `curious` or `refuse`. A four-second expression conveys attitude independently of run status. Navigation and reconnection do not replay it.

## Inspecting context and history

Cloud uses the [shared prompt framework](../code/prompts.md) with [embedded Cloud templates](../../internal/agent/prompts). The server supplies tools, modes and workspace parameters. In Responses requests the first `developer` message in `input` groups the base, role and capability policy. Separate windows hold workspace rules, important memories and task state.

Ordinary chats use the shared base with the Clara identity. The personal Agent uses its own base and delivery rules. The live workspace context lists connected computers and enabled SSH aliases. A connection change leaves the leading developer instructions, direct tool definitions and Code Mode catalog unchanged.

Cloud agents use Code Mode by default. Roles granted `shell` and terminal tools keep them even when no hosts are available. Commands and interactive terminals require a [connected computer or enabled SSH host](usage.md#connect-a-computer). Cloud account and project directories support file tools only. A persistent run can wait for its selected desktop to reconnect.

The model can call granted `read`, `view`, `shell`, `write`, `edit` and `reply` tools directly, plus `codemode` and `handoff` when available. Other tools run inside scripts. For example, `return await api("message_send", "manage_conversations")` retrieves delivery formats and conversation management contracts. The context panel and token budget use the same declarations as the model request. A task with no tools receives no tool declarations.

Subagents receive their role and the policies for their granted tools. A read-only researcher can use available memory and knowledge sources without maintenance instructions. A delegate granted only `reply` receives its assignment, applicable workspace rules and structured result contract without a workspace catalog, Code Mode, account memory or knowledge tools.

Persistent mode uses an independent verifier. It can call granted `read`, `view` and `shell` tools directly. In Code Mode it can inspect `api("report_verification")` and submit its verdict with `return await tools.report_verification({status, evidence})`. A `waiting` verdict also requires a positive `delay_ms`. The verifier has no `handoff` tool.

The context panel shows when instructions entered the request. It lists [Code Mode guidance](../code/prompts.md#code-mode-tools), shared terminals, delegation, child messages and structured replies separately when available. The journal records mode, rules, owned skills, date, time zone and memory changes immediately before the affected input. Task and access updates can reach the next step after current tools finish. Every request rechecks shared resources and removes revoked content, even if the reusable prefix changes. Budget previews use placeholders for transient images. The panel estimates matching prefixes locally. Only provider usage confirms cached tokens.

| Stored state | Purpose |
| --- | --- |
| `runs` | Both execution types, identified by run type |
| `resident_agents` and `resident_events` | Personal identity and inbox events |
| `delegations` | Links between assignments and executions |
| `messages` | Permanent message history until conversation or account deletion |
| `agent_contexts` | Working history and validated prompt windows |

Compressing, folding, restarting or resetting working context leaves message history intact. `compress_context` stores a summary. `fold_context` retains a retrieval hint and the current exchange. A project move or retry without a checkpoint rebuilds history in batches, initially within 4 MiB, with a cursor for older messages. Quotes longer than the configured preview (initially 8,192 Unicode characters) carry a reference and continuation offset.

Use `conversation_search` for recent chats or title and message matches. Pass `owner_id` to `message_search`, or set `scope="all"` to search across saved chats. The tool returns message bodies, segments and neighbors, excluding reasoning and calls. Temporary chats can only retrieve their own history.

## Prompt suggestion requests

After an ordinary or temporary chat commits a reply to a user, Cloud can generate one [prompt suggestion](usage.md#prompt-suggestions) in the background. The personal Agent skips prediction for all channels. The worker uses the final successful model request, appends its reply and a prediction instruction, and preserves the model, route, reasoning effort, tools and effective prompt cache key. No tools run for the prediction. The next real request uses the conversation history without the prediction instruction or the unaccepted draft.

Prediction usage counts toward account usage separately from the main turn's context estimate. Prefix reuse is possible when the provider sees matching input. A positive cache read count confirms a hit. A reported zero means no hit. An absent count means the provider did not report it.

The conversation holds the latest suggestion and its source turn. Starting a new turn or disabling predictions invalidates it. A late response cannot overwrite a newer suggestion. Branches start without a suggestion. A prediction does not alter unread counts, chat order or temporary chat expiration.

## Feedback records

Saved conversations and personal replies accept feedback. The first manual rating in an ordinary chat captures history through that reply, including tool input and output previews. Each preview retains up to 16 KiB of UTF-8 text with a truncation flag. This feedback snapshot is separate from the full command output in chat. Administrators retain the snapshot after edits or withdrawal of the rating, regeneration or conversation deletion. A failed ordinary turn also records execution-error feedback with the structured error and conversation and turn IDs. Deleting the account removes its feedback and snapshots.
