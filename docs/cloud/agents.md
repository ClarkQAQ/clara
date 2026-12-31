# How Cloud agents work

Use this reference when building a client or debugging a run. For the controls in the browser, see [Using Cloud](usage.md).

| | Conversation agent | Personal agent |
| --- | --- | --- |
| Entry point | An ordinary or temporary chat, including a project | The account's personal chat, a linked channel, an event or a heartbeat |
| Instructions | Coding base prompt and the conversation `AGENTS.md` | Assistant, companion and management prompts and a separate `AGENTS.md` |
| Planning | Propose a plan and wait for approval | Track work with `clara__plan__get` and `clara__plan__update`, coordinate saved chats with `clara__session` |
| Output | Stream a reply | Call `clara__message__send` for each delivery |
| Recovery | Branch checkpoints | Persistent context between runs, recovery checkpoint released on completion |

Each scheduler starts its own runs. The two agents share the account's models, file access and quotas. The personal agent calls a model when input arrives or a background check is due.

In ordinary chats, `channel` identifies the source of a message. The conversation agent replies in assistant text. Use `clara__subagent__send` to follow up with a child or `clara__session__send` to contact another saved session. Only the personal agent can use `clara__message__send` for delivery to a channel. Naming a tool in either custom instructions file does not grant access to it.

## Tools and execution details

Cloud enables all [tool groups](../code/tool-groups.md) available to the current role and task. This also applies to resumed work and child tasks. Older account and conversation settings that disabled groups have no effect.

Cloud and Code share the [plan update contract](../code/core.md#plan-updates). Only approved plans accept an `outcome` and `summary`.

Under **Settings → Personalization**, **Expand execution while running** controls whether the active group opens automatically in ordinary chats. The optional `appearance.expandExecution` defaults to false. Theme imports and appearance resets preserve this preference. Finished groups start collapsed. Manual choices apply to the selected group or step. The personal chat hides execution groups regardless of this preference.

`GetToolCallDetails` reads running commands and saved results with the same UTF-8 byte cursor. Start at offset zero and advance by `nextOffset`. While status is `running`, `hasMore` only describes the current snapshot. More output may arrive after the last page. Match live chunks by call sequence and byte offset, and read any missing range before appending newer output. A finished call can be inspected without rerunning it.

## Choosing a model for a child

In Code Mode, use [the subagent tools](../code/core.md#code-mode-subagents) to list children, send follow-ups and collect structured answers. The parent can change the model, reasoning level, working folder or granted tools for the next request. Child records survive a conversation restart. The first explicit follow-up reopens the saved history.

Both parents can call `clara__model__list` to see allowed aliases, display names, reasoning levels and the default. A child cannot list the catalog. Settings on `tools.clara__subagent__spawn` carry over to follow-ups. Use `tools.clara__subagent__configure` with `reasoning` to adjust the level or `reasoning: null` to clear the override. Open a child's activity to see its model and recorded reasoning level.

Swarm and Persistent raise only the main agent to the highest supported reasoning level during planning and execution. The main agent chooses a supported `reasoning` level per child based on its assignment. The automatic Persistent verifier and background title generation use the turn's ordinary effort. If no effort is set, the provider chooses.

Child selection follows the same rules in every mode.

| Fields supplied | Child selection |
| --- | --- |
| Neither | Conversation model and saved ordinary reasoning level |
| `reasoning` | Parent's model with the requested level |
| `model` | Selected model's default level |
| Both | Requested model and level |

An unavailable model or unsupported level fails the tool call before the child starts. In [Plan mode](usage.md#plan-mode), child agents inherit the mode. Each starts in the parent's working directory unless another location was requested. The `cwd` passed to `shell` applies to that command only. Both modes advertise the same tools. During planning, dispatch blocks dedicated write and publication tools and the instructions restrict shell use to investigation.

## Collecting decisions

In ordinary chats, both question tools run in Code Mode and take an ordered `questions` array. Each item has an `id` unique in the call, `text` and optional `options`. The UI groups all successful calls in a model response on one card.

- `await tools.clara__question__ask({questions})` pauses the script and ends the turn. Later non-question actions in that response are skipped. Answering resumes the saved script with an array of answers and resumes the originating plan if it is still paused.
- `await tools.clara__question__ask_async({questions})` returns a receipt with `status` and `question_id`. The agent can continue working. The reply joins a turn that accepts input or starts a new one.

The timeline shows one user message quoting each answered question in order. The model receives one `<send_user_message_question_reply>` block with a JSON array of `questionItemId`, `question` and `answer` values. Each `questionItemId` encodes the tool name, receipt ID and original zero-based index within that call. Skipping items preserves the other indices. Ordinary messages keep their original text.

## Working with other sessions

The `clara__session` Code Mode namespace combines session management and communication. Saved Cloud conversations share the account directory. A temporary chat cannot browse other conversations. Use `clara__session__list` with an optional `query` to search titles, messages and attachment names, including archived chats. Follow `next_cursor` for later matches. Filters include `project_id`, `archived` and `sort` (`manual` or `updated`). Check each entry's `actions` before contacting it.

1. Select a target by `id` or create an ordinary conversation with `clara__session__make`. Use `clara__session__configure` to change the model, reasoning effort or working directory. The personal agent can also set the title, pin, runtime and Plan mode.
2. Call `clara__session__send` with text, attachments or both. Use `reply_to` for a particular message. A busy target accepts a follow-up with `mode="queue"` or a steering input with `mode="steer"`. Save the receipt and read `clara__session__answer` for run status and recent final replies. The personal agent also receives callbacks for its assignments.
3. Inspect `clara__session__config` for pending questions and plans. Answer a synchronous or asynchronous question with `clara__session__send`, passing `turn_id`, the group's `sequence` as `question_sequence` and a `user_input` object keyed by question ID. Check `can_answer` for the group.
4. A pending proposal blocks the queue. Use `clara__session__send` with its `message_id` and `plan_action` set to `approve`, `revise` or `discard`. Include the requested changes in `text` when revising. A paused or blocked plan can be resumed with `plan_action="resume"` when its actions allow it.
5. Use `clara__session__queue` to inspect the queue. To change it, pass `queue_version` and `queue_action` set to `resume`, `steer` or `remove`. The latter two require the queued `message_id`. The personal agent can also choose `keep` or `clear` for a paused queue when steering via `send`.
6. Stop the active run with `clara__session__stop`. Use `clara__session__archive` with `archived=true` to archive an idle conversation and `archived=false` to restore it. `clara__session__remove` deletes an idle, unarchived ordinary conversation and its history.

Cloud projects have their own `clara__project` namespace. Use `list` to get the sidebar version, `make` and `configure` to manage projects and linked folders, `move` to change a conversation's project and `reorder` to apply a complete ordering at the current version. `remove` preserves conversations and workspace files. Read and edit project instructions with ordinary file tools.

## Account settings and billing

Use `clara__settings__config` to read one preference group or omit `group` to read all six. Each group has its own `version`. Pass that version and the changed fields to `clara__settings__configure`. If another client has saved the same group, read it again and reconcile the change. Other groups keep their own versions.

```js
const { appearance } = await tools.clara__settings__config({ group: "appearance" })
return await tools.clara__settings__configure({
  group: "appearance", version: appearance.version,
  values: { mode: "system", shared: { accent: "#8346bc" } }
})
```

Settings tools and WebUI saves publish the same versioned [page events](api.md#page-events) after the transaction commits. Connected tabs apply the saved preference without another write. A rejected or rolled-back edit publishes no change.

The groups are `appearance`, `sidebar`, `composer`, `locale`, `timezone` and `chat_folder`. Appearance supports shared or separate light and dark profiles. A nested edit changes only the specified profile fields. For the chat attachment directory, set `folder_id` to an account folder ID or `root`. The time zone uses an IANA location and shares its version with reminder settings.

`clara__billing__read` returns the account balance, active subscription or default plan, account rights, quota windows with remaining percentages and reset times, storage use in bytes and tokens used this UTC month. `clara__billing__list_requests` accepts `from` (inclusive) and `until` (exclusive) in Unix milliseconds, plus `model`, `source`, `kind` and `state`. The first page includes active requests and up to 50 completed records, using the Cloud request history page size. Pass `next_before` as `before` to read older records. `cache_hit_rate` is the fraction of input tokens served from cache when reported. `balance_amount` records the actual balance debit.

## Managing automation rules

The personal agent uses the `clara__automation` Code Mode tools. `list` searches rule titles, trigger types and prompts. `config` reads a rule by ID, including its next scheduled time or its IMAP check status. Timestamps use Unix milliseconds. Credentials and inbox tokens are omitted from results.

```js
const rule = await tools.clara__automation__make({
  kind: "cron", title: "Morning review",
  expression: "CRON_TZ=Asia/Shanghai 0 9 * * 1-5",
  prompt: "Summarize today's upcoming reminders."
})
return { id: rule.id, next: rule.next_at }
```

A cron expression uses five fields and UTC unless an IANA time zone is supplied. Other trigger kinds are `inbox` for an HTTP inbox and `imap` for new mail. `configure` changes only the supplied settings, including `enabled`. The trigger kind stays fixed. `run` queues one cron run even if the rule is paused. `runs` returns a history page and a `next_before` cursor to pass as `before`. `remove` deletes the rule and clears pending runs.

## Delivering a personal reply

Use `clara__channel__list` to discover destinations and their `attachment_types`. Each `clara__message__send(channel, text?, attachments?, reply_to?)` sends a separate message. Use `reply_to` to choose a message on that channel. Send plain text for conversation and attachments such as `{"path":"report.pdf","type":"file"}` for formatted work. Acknowledged external sends report `delivered_types`. Check an unknown delivery before retrying.

Only explicit sends reach the user. The runtime persists and deduplicates each one. After user or channel input, a text-only result triggers one private reminder to send the message. A second such result fails the run. Internal events and deliberately empty replies may stay silent. Recovery preserves this state and skips completed sends. Web chat aggregates delivery status across channels. Unidentified older messages show an unknown source.

The personal timeline uses `GetClara`, `SendClaraMessage`, `GetClaraTimeline`, `WatchClara`, `StopClaraRun`, `ControlClara` and `RewriteClaraContext`. Earlier RPCs remain available.

### Inbox and outbox

Mailbox tools are available to the personal agent. Use `clara__inbox__list` to search subject, sender, topic or body with `query` and filter by `source` (`manual`, `http` or `imap`) and `read`. Listing preserves the unread state. `clara__inbox__read` accepts a `message_id` from the list or a notification and marks the message read. The result is JSON text containing the task, source and complete payload, preserving large numeric literals.

`clara__outbox__list` searches sent messages by text or recipient and supports `channel`, `recipient` and `status` filters. A send containing multiple attachments appears once. Use `clara__outbox__read` with its `message_id` to retrieve the text, all attachments, reply reference, channel and delivery status. Both mailboxes use the inbox history page size of 20 messages. Pass `next_before` as `before` with the same filters to continue.

### Profile and expressions

Every model step reads the current personal agent name. A `profile.name_changed` event can trigger a short acknowledgment. The default avatar accepts `clara__face__set_expression` with `gentle`, `happy`, `shy`, `surprised`, `wink`, `concerned`, `love`, `affirm`, `curious` or `refuse`. A four-second expression conveys attitude independently of run status. Navigation and reconnection do not replay it.

## Inspecting context and history

Cloud uses the [shared prompt framework](../code/prompts.md) with [embedded Cloud templates](../../modules/chat/cloud/prompts). The server supplies tools, modes and workspace parameters. In Responses requests the first `developer` message in `input` groups the base, role and capability policy. Separate windows hold workspace rules, important memories and task state.

Ordinary chats use the shared base with the Clara identity. The personal Agent uses its own base and delivery rules. The live workspace context lists connected computers and enabled SSH aliases. A connection change leaves the leading developer instructions, direct tool definitions and Code Mode catalog unchanged.

Cloud agents use Code Mode by default. Roles granted `shell` and terminal tools keep them even when no hosts are available. Commands and interactive terminals require a [connected computer or enabled SSH host](usage.md#connect-a-computer), or an available container. Cloud account and project directories support file tools only. A persistent run can wait for its selected desktop to reconnect.

Direct calls are limited to `read`, `view`, `write`, `edit`, `shell`, `codemode` and `handoff`, subject to role and model capabilities. Scripts can use the five basic tools and all granted script tools. For example, `return await api("clara__message__send", "clara__session")` retrieves delivery formats and conversation management contracts. The context panel and token budget use the same declarations as the model request. A task with no tools receives no tool declarations.

Subagents receive their role and the policies for their granted tools. A read-only researcher can use available memory and knowledge sources without maintenance instructions. A child with a result schema submits JSON in its final answer. The host validates the result and asks the child to correct invalid output.

Persistent mode uses an independent verifier. It can call granted `read`, `view` and `shell` tools directly. In Code Mode it can inspect `api("clara__verification__report")` and submit its verdict with `return await tools.clara__verification__report({status, evidence})`. A `waiting` verdict also requires a positive `delay_ms`. The verifier has no `handoff` tool.

The context panel shows when instructions entered the request. It lists [Code Mode guidance](../code/prompts.md#code-mode-tools), shared terminals, delegation, child messages and structured replies separately when available. The journal records mode, rules, owned skills, date, time zone and memory changes immediately before the affected input. Task and access updates can reach the next step after current tools finish. Every request rechecks shared resources and removes revoked content, even if the reusable prefix changes. Budget previews use placeholders for transient images. The panel estimates matching prefixes locally. Only provider usage confirms cached tokens.

| Stored state | Purpose |
| --- | --- |
| `runs` | Both execution types, identified by run type |
| `resident_agents` and `resident_events` | Personal identity and inbox events |
| `delegations` | Links between assignments and executions |
| `messages` | Permanent message history until conversation or account deletion |
| `agent_contexts` | Working history and validated prompt windows |

Compressing, folding, restarting or resetting working context leaves message history intact. `clara__context__compress` stores a summary. `clara__context__fold` retains a retrieval hint and the current exchange. A project move or retry without a checkpoint rebuilds history in batches, initially within 4 MiB, with a cursor for older messages. Quotes longer than the configured preview (initially 8,192 Unicode characters) carry a reference and continuation offset.

Use `clara__session__list` for recent chats or title and message matches. Pass `owner_id` to `clara__context__list`, or set `scope="all"` to search across saved chats. Use `clara__context__read` with a message ID, an `around_seq` anchor or exclusive `after_seq` and `before_seq` bounds. Results exclude reasoning and tool calls. Temporary chats can only retrieve their own history.

## Prompt suggestion requests

After an ordinary or temporary chat commits a reply to a user, Cloud can generate one [prompt suggestion](usage.md#prompt-suggestions) in the background. The personal Agent skips prediction for all channels. The worker uses the final successful model request, appends its reply and a prediction instruction, and preserves the model, route, reasoning effort, tools and effective prompt cache key. No tools run for the prediction. The next real request uses the conversation history without the prediction instruction or the unaccepted draft.

Prediction usage counts toward account usage separately from the main turn's context estimate. Prefix reuse is possible when the provider sees matching input. A positive cache read count confirms a hit. A reported zero means no hit. An absent count means the provider did not report it.

The conversation holds the latest suggestion and its source turn. Starting a new turn or disabling predictions invalidates it. A late response cannot overwrite a newer suggestion. Branches start without a suggestion. A prediction does not alter unread counts, chat order or temporary chat expiration.

## Feedback records

Saved conversations and personal replies accept feedback. The first manual rating in an ordinary chat captures history through that reply, including tool input and output previews. Each preview retains up to 16 KiB of UTF-8 text with a truncation flag. This feedback snapshot is separate from the full command output in chat. Administrators retain the snapshot after edits or withdrawal of the rating, regeneration or conversation deletion. A failed ordinary turn also records execution-error feedback with the structured error and conversation and turn IDs. Deleting the account removes its feedback and snapshots.
