# How Clara builds a model request

A resumed conversation can show the original transcript even after the model has received a summary. The runtime keeps three representations so replay, recovery and model input can evolve independently.

| Representation | Purpose | Lifetime |
| --- | --- | --- |
| Transcript | User messages, replies, tool calls and results for replay and branching | Stored by the host |
| Context window | A journal of changes to rules, mode, environment and task state, anchored to the transcript | Checkpointed with the session |
| Request | The messages, tools and permitted media the selected model can see | Rebuilt for each call |

For example, a user changes from Plan to Agent halfway through a conversation. The next request carries a mode notice just before the affected input. The earlier turns keep their original context. The visible transcript stays free of internal state updates.

## Request composition

The first developer message combines the selected model's [all-requests prompt](configuration.md#model-prompts), Clara's base, the model's Agent prompt, then the current role, capabilities and applicable workflows. In Code, `SYSTEM.md` replaces the base and `APPEND_SYSTEM.md` extends it. Both model prompts stay outside that base. Ordinary Cloud conversations and Clara Code share the base with different product names. The resident assistant has its own channel and delivery rules. A delegate or verifier gets a short assignment contract and its specific role. A structured reply can be the delegate’s only tool.

Each Agent uses the prompts for its own model. The context preview and budget include the effective prefix. Clara keeps the model prompts out of the transcript and window journal, so switching models replaces these instructions without changing earlier replies. Compaction summaries use only the all-requests prompt alongside the existing summary instructions. [Next-message suggestions](#next-message-suggestions) reuse both prompts from the original request.

The host computes the effective catalog before building the prompt. Code omits shell execution and terminal mutations from read-only explorer and reviewer requests during execution. Plan keeps permitted diagnostics and omits editing guidance. The host continues to check calls against the active mode.

A mode notice activates workflows. A window loads a workflow's body the first time it is needed and again after a revision. Returning to an unchanged workflow takes only the notice. On resuming a window with the previous verbose Code Mode, workflow or reply templates, Clara refreshes generated instructions once. Prior mode decisions, user rules, live sources and conversation messages keep their own lifecycles.

Swarm and Persistent authorize proactive delegation when the main agent has the spawn tool. The workflow asks the agent to launch independent assignments immediately in one Code Mode batch using `Promise.allSettled` and `tools.clara__subagent__spawn`, keep working locally and verify the combined result. Only the main agent automatically uses the highest supported reasoning level. It selects effort per assignment, using lighter reasoning for routine checks and deeper reasoning for complex work, and can adjust it on follow-up. Plan mode limits delegation to investigation. Persistent adds independent verification during execution.

Next come contextual user messages with scoped `AGENTS.md` rules, skills and knowledge sources, environment, task state and memory. An actual user submission always gets its own message. A fragment's role, kind, source and scope identify what it replaces. Changes at the same new boundary can share a message. Clara keeps tool calls adjacent to outstanding results.

| Event | Re-evaluate |
| --- | --- |
| Create a window | Collaboration rules and role |
| Change capabilities | Tool guidance and schemas |
| Deliver input | Mode, rules, skills, date, time zone and memory |
| Finish a tool batch | Directory, access, checklist, goal, tasks and terminals |
| Prepare the wire request | Current identity, shared sources and media |

Cloud checks live sources against saved digests. Unchanged content keeps its place. Revocation or replacement removes it from the old position and may shorten the reusable prefix. The checkpoint omits live bodies. Cloud preserves the delivery time zone and associates media with its input or tool batch.

### Code Mode tools

The SDK, Code and Cloud build the tool guidance from the current step's catalog. The fixed `codemode` description explains the JavaScript environment, discovery and output. The separate `<codemode>` section describes the script results of available direct tools and lists the enabled namespaces. It also works in a session without a shell. For example, `return await api("clara__subagent")` shows the current delegation API. Spawn options, structured returns and terminal cursor behavior are described during discovery for agents with the corresponding grants. A reply-only child receives no Code Mode section. When `view` is granted, the script guidance includes `image(await tools.view({path}))`. The tool description covers image output for MCP blocks as well.

Independent verification follows the same discovery rules. The assignment supplies the status values and the submission call. Only a verifier receives `tools.clara__verification__report`. Its catalog and context estimate omit `handoff`. The parent receives the verdict through [the runtime review](core.md#runtime-modes).

The namespace list uses Pi Roam's 4,096 UTF-16 code unit presentation budget for the combined lines. Names always remain visible, even when the names alone exceed that budget. Descriptions share the remaining space and may become shorter or disappear. Use `return await describeNamespace(name)` for the full details. This does not limit tools or calls.

The SDK applies [Code Mode](../../pkg/codemode/README.md) when a step has callable tools. `prompt.Prepare` and `prompt.PrepareProviders` use the step's active catalog for guidance and prefix tracking. When building prompts manually, pass the granted local tools to `prompt.Config.Tools`. For a child use `TaskScope.PromptTools` and measure that catalog with `TaskScope.PromptDefinitions`. This accounts for live grants, MCP tools, structured replies and handoff availability. The default compactor measures only the declarations sent to the model.

### Environment and authority

`prompt.Environment.Fragments()` describes `cwd`, shell, `current_date`, `timezone` and `filesystem` with workspace roots and actual access. A date alone conveys neither the current clock time nor the send time. Model identity, image support and token budgets belong to routing and capability checks.

Code uses native host paths. Agent and Plan share a tool catalog. The host enforces permissions at dispatch, including exploratory commands and SSH in Plan and read-only operation in standalone Review. Rule files have contextual user authority. Attachments and tool output keep their own provenance.

### Explicit skill mentions and availability

Typing `$skill-name` creates a mention. The agent opens the selected `SKILL.md` and its resources with `read`. A mention does not preload the file or elevate its instructions.

Discovery selects the nearest definition before filtering disabled canonical paths. Disabling a project skill leaves its shadowed definitions hidden. On the next input Clara updates the catalog. Disabling discovery leaves ordinary file access unchanged. Previously read text remains in history. [Manage skills](usage.md#skills)

### Provider mapping

Responses places the leading `developer` message in `input`. Completions preserves the same order in `messages`. A host can opt into `provider.WithSystemInstructions(true)` for leading Responses system text. An explicit `ProviderOptions.Instructions` takes precedence. Unknown roles and non-text developer content fail before dispatch. Management metadata stays local.

When Code Mode resumes locally after a question or a checkpoint, the transcript keeps the continuation for recovery. Both protocols send its script and result as `<codemode_resume>` user context at the point of resumption, including any error or supported media. Only the original model call has provider-issued tool and reasoning records. Those records stay in their original order.

Each call carries the full prepared request. Stable placement allows a provider to reuse a prefix, with actual reuse determined by the endpoint. Pass structured paths and command parameters to the templates. For new hosts, see [window preparation](core.md#prepare-a-request). Existing hosts can use `prompt.System`, `prompt.Default`, `prompt.Context.Message` and stateless `Assemble`.

### Next-message suggestions

An eligible foreground turn can supply `AgentStreamCall.OnSuggestionSource` with its last successful model request and reply. `SuggestionSource.Predict` uses that snapshot once, after the host has saved the turn. It appends a synthetic user message inspired by [Codex's suggestion prompt](https://github.com/openai/codex/blob/e154f7b80789b742b162cf0e44de0bc021068a20/codex-rs/tui/assets/prompt_suggestion.txt). The model can return one line in the user's voice or decline to suggest anything. The predictor never receives unsent edits from the input box.

For a prepared request A and reply B, prediction sends A + B + the instruction. The next ordinary request can reuse A + B and append the actual user input. The model, reasoning effort, tool definitions and existing cache key stay the same. Prediction sets `tool_choice` to `none` and bypasses the agent loop. The gateway pins it to the source candidate and keeps the foreground Codex WebSocket available for continuation. A failed prediction cannot switch the foreground route.

The synthetic instruction and draft never enter the transcript, journal or context estimate. The host accounts for prediction usage separately. A reported zero cached tokens indicates a miss. An omitted count leaves reuse unknown.

## Context checkpoints

1. The host reads `PrepareStepFunctionOptions.ContextState` and builds the next window. Queued input carries a captured snapshot. When the session consumes it, the session assigns the transcript boundary.
2. A non-nil `PrepareStepResult.ContextState` replaces the optional JSON in `core.State.ContextState`. JSON `null` resets it. Clara commits pending input and journal changes before dispatch. Failed persistence retains the previous window and prevents the model call.
3. `AgentStreamCall.OnContextState` observes the checkpoint. `Session.ContextState()` returns a copy.

Window v3 reconstructs active state from ordered changes. Journal length and serialized size do not trigger compaction. The host retains changes until a rewind, fold or compaction remaps the window. On loading a v1 or v2 checkpoint, Clara discards generated tool instructions and rebuilds them from the active catalog at the next preparation. User instructions, mode decisions and transcript history remain intact. Invalid anchors and unsupported versions fail validation.

### Recovery, rewind and migration

- Use `Window.Cut` at a verified branch point. A different transcript starts a new window. After folding or compaction, `Window.Remap` replays retained changes in transcript order. A plan update can precede the first retained user message. Updates inside a tool round move together to the first boundary after all results arrive.
- Older sessions without checkpoints rebuild a prefix. Restoring a legacy window removes obsolete `project_root`, `model`, `image_input`, `effective_context_window`, `local_datetime` and `timestamp` fields from a copy. Empty entries drop out. Other changes keep their anchors. The next atomic checkpoint saves the result without rewriting the transcript.
- On the first Code Mode request after a tool namespace upgrade, Clara refreshes generated tool guidance using the active grants, including for queued input. It keeps mode decisions, project rules, user messages and historical tool exchanges. The same refresh applies to legacy instructions for line-anchored edits, command sessions and delegation.
- Recheck live terminal, goal and task state after recovery. A recorded process ID alone cannot restore a running process.

## Window budgets and compaction

Cloud, Code and the SDK check the next projected request before dispatch, including tools, anchored context, new submissions and follow-ups. Use the selected model's raw window, or 262,144 tokens when unknown. [Cloud settings](../cloud/limits.md#context-compaction) and [Code settings](configuration.md#context-window-and-compaction) allow per-model overrides.

| Phase | Default trigger | Behavior |
| --- | --- | --- |
| Background | Usage exceeds the window minus 16,384 reserve tokens and 32,768 additional tokens | Prepare one summary of a completed prefix while the model continues. Zero additional tokens disables this phase. |
| Blocking | Usage exceeds the window minus 16,384 reserve tokens | Use a valid completed summary or cancel unfinished work and summarize synchronously. A configured request byte budget can also trigger this phase. |

Thresholds stop at zero. A matching provider total already covers the previous assistant response. Count only added input, tool results and steering on top of that total. When a response omits usage, keep the last measured total and count its unmetered successors, including assistant output. A changed route, catalog or message prefix requires a fresh estimate. Clara estimates roughly four visible UTF-8 bytes per token and 1,844 tokens per standard image, using the model's actual modality projection. Local recovery metadata is excluded. A final answer ends the turn without waiting for a summary.

Cloud conversations and open Core sessions own their background work across turns. A request checkpoint identifies the exact prefix being summarized. A late result can fill that marker without changing the transcript, pending input or usage. After a restart the next preparation checks the marker, uses a completed result or starts a fresh summary for a matching interrupted prefix. Replacing the history, changing models or disabling the background phase invalidates incompatible work.

### Replace working history

1. Walk back through completed messages to a target of 20,000 recent tokens. Pick a user or assistant boundary that keeps parallel tool calls and all corresponding results together. Even at zero, the most recent completed message or tool exchange stays together when selecting a cut. Short histories without a useful cut stay intact until manual compaction, a hard limit or provider rejection requires a rewrite.
2. Ask the model for a handoff without callable tools. Both phases omit reasoning and substitute attachment descriptions for binary payloads. A cut inside a long task gets a separate progress summary for that task. If the blocking summary itself overflows, first abbreviate large tool results and then remove eligible older items in complete groups from the temporary request. The handoff reports the omissions. Preserve the current task and earlier handoff. Cancellation, truncation and invalid summaries leave the working history intact.
3. Validate the candidate against its original and projected prefix, scope, model, policy and instructions. Keep active requests, steering, attachment references and every appended message. Remap the context journal and carry forward script checkpoints and subagent state. If a retained round alone prevents the replacement from fitting, retry with the completed prefix through that round. Unsent inputs stay outside the summary.
4. Merge successful file operations from direct tools and nested Code Mode calls with the previous checkpoint. Files read or viewed and files written or edited are listed separately. A modified path appears only in the modified list. When the list would exceed the hard window, retain the paths in metadata and include counts in the handoff.
5. Checkpoint the replacement history and window together at a safe step. Original attachments, transcript replay and fork points remain available. If history ends at an existing handoff, a repeated manual compaction with no extra instructions reuses that handoff.

On a provider context rejection or an unexpectedly early length stop, [Core can retry the same step once](core.md#stream-results-and-recover-from-errors) after a forced rewrite. A normal output limit, an unsafe stream reset or a committed tool effect cannot trigger this retry. A generation that already performed blocking compaction cannot start another rewrite. Adopting a completed background handoff leaves that recovery available.

## Prefix diagnostics

`Window.Observe` compares hashes of the prepared messages and normalized tool declarations. Inspect the matching message count, estimated prefix and added tokens, first difference category and changed fragments. The transcript fingerprint establishes journal ownership. The usage signature determines whether the previous estimate still applies. Only provider usage establishes an actual cache hit.

## Verification

Run `sh scripts/check-code.sh` for shared runtime changes. Local model and protocol fixtures cover ordering, role mapping, rule replacement, skills, media, invalid arguments, tool pairing, compaction rollback and old-session forks. Use the PTY or tmux checks for terminal rendering. [Development guide](development.md)
