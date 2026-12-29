# Work in the terminal

Start [Clara Code](README.md#quick-start) in the repository you want to change. A typical session begins with a question, continues with a reviewed plan, and ends with a patch you can inspect in the same terminal.

1. Ask *“Which code paths would need to change to add a new export format?”* in Plan mode.
2. Answer any questions and review the **Proposed Plan**. Approve it in the current conversation or start a fresh one for the work.
3. Run `/plan checklist` to see progress. Send an instruction with Enter to steer work in progress, or use `/queue follow TEXT` to queue it.
4. Inspect `/diff` and ask for a read-only `/review`. Return later with `clara-code resume`.

[Shortcuts](#commands-and-shortcuts) · [Models](#model-and-reasoning-selection) · [Sessions](#sessions-and-input-history) · [Files](#files-and-git) · [Background commands](#background-commands)

## Commands and shortcuts

Type `/` to browse commands. Move with ↑ and ↓, complete with Tab and confirm with Enter. Esc dismisses the menu without losing your draft.

Opening, switching or resuming a conversation selects one example for the empty input. It stays fixed until you leave the conversation. The example cannot be accepted or sent.

After a successful reply, the empty input shows *Predicting…* while Clara prepares a suggestion. You can type immediately or press Esc to cancel. The indicator stays still with `tui.animations = false`.

When a suggestion appears in dim text, type a matching prefix to see the remaining text, press Tab to insert it for editing, or Esc to dismiss it before using Esc twice to rewind. Enter sends only the draft. Command and skill menus take priority. Remap Tab and Esc with `complete_command` and `cancel` in the composer keymap.

Clara matches prefixes locally. Unsent drafts, prediction instructions and ignored suggestions stay out of the chat history. Failed or interrupted turns, pending questions, plan approvals and queued follow-ups skip prediction. [Configure prompt suggestions](configuration.md#terminal-ui) to control the extra background request.

Press Tab or type a space after a group marked `›` to browse its subcommands. Enter opens the menu for `/run`, switches to Plan mode for `/plan` and opens the model picker for `/model`.

To view the execution checklist, type `/pl`, press Tab, type `ch` and press Tab again. Press Enter to run `/plan checklist`.

| Action | Key or command |
| --- | --- |
| Submit input or steer an active turn | Enter |
| Insert a newline | Shift+Enter in terminals that support extended keys, or Alt+Enter / Ctrl+J |
| Attach or manage images | Ctrl+V, `/attach PATH`, or Ctrl+G. Delete removes a selected attachment. |
| Search prompts and slash commands | Ctrl+R, then Up/Down to select and Enter to recall |
| Edit a previous message and create a branch | Press Esc twice with empty input. Use Left/Right to select, Up/Down to scroll, Ctrl+T to toggle details, and Enter to confirm. |
| Create, resume, or fork a conversation | `/new`, `/resume [ID]`, or `/fork` |
| Clear the terminal and start a new conversation | `/clear`. The old session remains resumable. |
| Find a saved message and read later corrections | `/search TEXT`, Enter, then ←/→ |
| View usage and configuration | `/status` |
| Select a provider, model and reasoning effort | `/model` or `/model set [--provider ID] MODEL [EFFORT]` |
| Toggle Swarm or Persistent reasoning | `/model swarm` or `/model persistent` |
| Switch between Agent and Plan | Shift+Tab, or `/plan off` and `/plan` |
| Turn the latest Plan mode reply into a proposal | `/plan propose` |
| Browse execution checklist updates | `/plan checklist` |
| Pause, resume, or discard a plan | `/plan pause`, `/plan continue`, or `/plan discard` |
| Interrupt a turn | Esc or `/run cancel` |
| Resume unfinished Persistent work | `/run continue` |
| Reopen pending questions | `/run answer` |
| Expand or collapse reasoning, scripts and tool output across the conversation | Ctrl+O |
| Fold or reopen a section or script | `/run steps` |
| Follow a command or copy a saved command or script result | [`/run output`](terminals.md#single-commands-and-execution-steps) |
| Queue follow-up instructions | `/queue follow TEXT` |
| Show pending messages and select one to edit | `/queue` |
| Return a pending message to the editor | `/queue edit NUMBER` |
| Inspect, compact, or fold model context | `/context`, `/compact`, or `/fold` |
| View the working directory | `/pwd` |
| View changes | `/diff`. Use Tab to switch staged, unstaged, and untracked views, and n/p to change pages. |
| Review current Git changes without writing | `/review [TEXT]` |
| List terminal windows, including during a turn | `/terminal` or `/terminal list` |
| Attach to a window or start a shell | `/terminal attach WINDOW` or `/terminal open` |
| Detach or close a window | Ctrl+] to detach, `/terminal close WINDOW` to terminate |
| View MCP connections or manage skills | `/mcp` or `/skills` |
| Sign in to Clara Cloud or switch instances | `/cloud login [INSTANCE]` |
| Sign out and disconnect the device | `/cloud logout` |
| Show help or exit | `/help` or `/exit` |

## Agent and Plan modes

New conversations default to Plan. Press Shift+Tab or use `/plan off` and `/plan` to switch. Both modes see the same tool catalog. During planning, Clara can search files, consult read-only MCP tools, delegate research and investigate with Shell or SSH. Plan instructions allow diagnostics, tests and builds that preserve source and task state. The host blocks dedicated write tools. File and shell operations use your OS permissions.

### Approve or revise a plan

If the last Plan reply is plain text, `/plan propose` turns it into a proposal without another model call. Use ↑/↓ and Enter or keys 1–3 to choose where to run the plan or to keep planning. Esc leaves the proposal available.

Approval records `Please implement the plan.` and passes the full plan to the executing agent. Execution runs in Agent mode. To keep planning follow-ups, set [`disable_plan_mode_on_approval`](configuration.md#model-providers) to `false`.

Each time the agent changes a step or its status, the updated checklist appears once in the transcript. It scrolls up with the rest of the conversation. Press **Ctrl+O** to inspect the underlying tool calls.

Use `/plan checklist` during or after a run to review the full list. Switch revisions with ←/→ and scroll with ↑/↓.

### Pause and resume

Use Esc or `/plan pause` to pause approved work. Switching off Plan mode manually during execution also pauses the workflow. Type `/plan continue` in either mode to resume after a pause or a blocker. If a newer proposal is waiting, approve it to replace the paused plan or discard it with `/plan discard` first.

The mode, proposal and execution state survive a restart. A fork inherits the transcript and has its own workflow.

## Interactive questions

A group containing `request_user_input` ends the turn and pauses approved work with its checklist intact. With only `request_user_input_async`, work continues while you answer. Pending questions survive restarts.

| To | Use |
| --- | --- |
| Choose an option and move to the next unanswered question | Press its number. Press Enter to send the completed group. |
| Browse options or supply your own answer | ↑/↓ or free text. **None of the above** stays open for notes. |
| Edit the note on an option | Tab to edit, Esc to clear |
| Move between questions outside a text editor | ←/→ |
| Accept or skip the current question | Enter or Ctrl+S |
| Hide the group and keep the draft | Esc outside the note editor |
| Reopen pending questions | `/run answer` |

Finishing the group sends one message containing the questions you answered. Skipping every question ends the group without starting a turn. You can send ordinary messages while the group is hidden.

## Using Clara Cloud

Run `/cloud login cloud.example` and approve the request in your browser. Use the printed link if needed. The browser must reach the local callback. Esc cancels sign-in. Running `/cloud login` again reuses the current login. A failed switch to another server leaves the previous login intact.

For a [Codex subscription managed by Cloud](../cloud/configuration.md#codex-oauth-channels), select the Cloud alias in `/model` or run `/model set --provider clara-cloud coding` if the alias is `coding`. The administrator manages the upstream login. CLI, TUI and ACP use the same Cloud session.

Code sends model inputs and tool results to Cloud and runs tools locally. Signing in alone leaves the computer offline in Cloud. To let Cloud agents access the machine, [run the device connector](../device-agent/README.md).

The terminal, CLI, ACP and device process share a login per data directory. Signing out through any of them or revoking the session in Cloud ends both types of access. If Cloud is unreachable, Code clears the local credentials and reports the remote failure. Your own providers remain available.

## Model and reasoning selection

Open `/model` to refresh the catalog. Choose a provider, model and Agent reasoning level. With ordinary levels, choose a separate Plan level or inherit the Agent level. **Swarm** and **Persistent** apply to both Agent and Plan. Esc returns to the previous screen and Ctrl+C cancels.

To select directly, use `/model set` with the complete catalog key or Cloud alias. Without `--provider` Clara keeps the current provider. An ordinary effort applies to the active mode and exits Swarm or Persistent. Switching models without specifying an effort keeps Swarm or Persistent active.

```text
/model set coding high
/model set coding swarm
/model set --provider gateway coding
/model set --provider clara-cloud test/model:v1 high
```

Choose **Current session only** to retain the selection on resume. **Set as user default** also writes [user settings](configuration.md#model-providers) for new sessions. Project-only mappings stay local to the session. If saving the default fails, the session keeps the choice.

Use `/status` to check login, capabilities and reasoning. Reopen `/model` to retry a missing catalog or `/cloud login` to renew an expired login. Changes to models and reasoning appear as dividers when you send a prompt. The dividers survive resume and use no context tokens.

## Runtime modes

| Mode | What changes |
| --- | --- |
| Standard | Uses the saved reasoning settings and follows the active delegation instructions. |
| `/model swarm` | Launches independent work in parallel as soon as it is identified. The parent continues its own work, integrates results and checks the outcome. |
| `/model persistent` | Adds independent verification to Swarm and continues work until completion, a required decision or a blocker. |

Swarm and Persistent use the [highest advertised reasoning level](configuration.md#model-providers) for the main agent only. The main agent chooses a level for each [delegated task](#delegated-tasks). Persistent's automatic verifier uses the saved ordinary Agent level.

Select an ordinary level in `/model` or repeat the active command to return to your saved Agent and Plan levels. Planning still requires approval. Keep Code running during timed waits. After a restart, reopen the session and use `/run continue` for unfinished Persistent work. An unfinished approved plan takes priority. Use `/plan continue` to resume only the plan.

## Sessions and input history

| Goal | Action |
| --- | --- |
| Reopen work in another terminal | `clara-code resume --cwd /path/to/project` or `/resume [ID]` |
| Inspect earlier tool output | Press Esc twice on an empty input, then Ctrl+T |
| Branch at the current point | `/fork` |
| Rewrite a previous prompt | Press Esc twice, select it, then press Enter |
| Recall a prompt or command | ↑/↓ or Ctrl+R to filter, then Enter to edit |

A branch shows its origin in the transcript. Editing an earlier request restores context from before that message. Files and command effects stay as they are on disk.

The project resume list puts plan approvals and blocking question groups first, followed by asynchronous groups. Each count represents open groups, including groups you have already seen. Opening a conversation restores its current questions and plan. **Questions unknown** means the older session lacks saved counts. Code checks the questions on restore and saves counts with the next checkpoint.

### What gets saved

- **Sessions.** The first submission creates a record in `sessions.sqlite3`. Code upgrades that database in place and leaves legacy `sessions/` and `turns/` JSON files untouched. Each session has its own lock. Different processes can open different sessions in one project. Closing a session ends its children and shell processes. The context meter tracks model input. Code saves checkpoints, rewind snapshots, turn transcripts and session metadata independently of that meter. Their size and the number of sessions in a project depend on available storage and database capacity.
- **Original messages.** SQLite stores new submissions, accepted steering and follow-ups, form answers, visible assistant responses, questions and proposed plans alongside their turn. Each submitted message in a batch keeps its own position. Supplied history stays out of the submission. A plan approval records the action. The injected plan, private reasoning, tool arguments and discarded retries stay out of message search. Images retain their references. Forks share earlier turns, including late input. Deleting a turn removes its saved messages.
- **Recall.** `history.jsonl` keeps input history across sessions without evicting older entries by count or file size. Records include `session_id`, RFC3339 `ts`, text, kind and optional attachment references. Code expands command abbreviations, collapses adjacent duplicates and omits `/clear`. Writers append under a process lock. A read reports malformed entries and retains valid ones. If the final record lacks a newline, the next write atomically replaces the file with the valid records and the new entry.
- **Search.** Ctrl+R prefers consecutive matches and then recent entries. Enter recalls a draft with available images and skills. A second Enter submits it. Esc or Ctrl+C returns to the original draft. Remap `history_search` under `[tui.keymap.composer]`.

## Conversation search and context

Use `/search TEXT` for a case-sensitive literal search of saved user and assistant messages in this project. Choose a match and press Enter. Use ←/→ to read adjacent messages in that branch, including corrections that omit the search term. Use ↑/↓ to scroll, n/p for more pages of the same message and Esc to return to the selected result. Select **Next page** or repeat `/search` to advance through matches.

The agent can use `message_search` in the current session or with `scope: "project"`, then `message_read` to retrieve originals. These tools can read beyond the terminal's display excerpts. To keep individual results manageable, Code returns up to 20 hits or 8,192 Unicode code points per page. Follow the returned positions for more. See [search positions and coverage](acp.md#conversation-search-and-context).

**Partial** marks a published fragment from an unfinished response. Earlier versions may have kept only a display excerpt. Code identifies a known cut as **truncated** and unverifiable completeness as **unknown**. An incomplete history can omit a match. Missing image files retain their names and references and appear as unavailable.

`/context` displays the prompt, up to 20 recent history messages, tools and estimated usage without a model call. `/fold` keeps the latest complete exchange in working context. `/compact` requests a summary. Both leave earlier messages available for search and replay. [How context works](prompts.md)

While `/compact` runs, you can keep typing, select skills and attach images. Enter adds a pending steering message. Use `/queue` to edit it. When compaction finishes, Clara sends the queued messages together in submission order and leaves your unsent draft in place. If you interrupt compaction with Esc or it fails, the messages return to the editor ahead of your draft.

## Skills

Type `$` at a word boundary, filter by name or description and press Enter or Tab to insert a skill. Shell variables such as `$HOME` stay literal. Arrow keys and Delete treat a mention as a unit. With color enabled, skill mentions and inline image markers stay highlighted in queued and sent messages. The agent reads the selected definition with `read_skill` and supporting files with `read_skill_resource`.

Use **Enable/Disable Skills** in `/skills` to toggle entries with Space or Enter. Code saves the choice by canonical file path in `skills-state.json`. The nearest definition wins even when disabled. The next request refreshes discovery for the main agent, children and ACP. Toggling a definition leaves file access and previous messages unchanged. [Skill locations](configuration.md#rules-and-skills)

## Images

Press Ctrl+V to paste image data from the clipboard. Paths typed, pasted or dragged into the terminal stay as text. To attach a file, run `/attach PATH`. The command accepts multiple paths, quoted or escaped spaces and `file://` URLs.

Move across an inline `[Image #1]` marker with the arrow keys or delete it as a unit. Ctrl+G shows filenames and dimensions. Submit images alone, alongside a prompt, as steering or in `/queue follow`. A failed submission preserves the draft. Steering waits for the whole tool batch. At the end of a reply, remaining messages enter the next turn in submission order. Interrupting a turn with Esc returns pending inputs to the editor before the current draft.

| Platform | Clipboard support |
| --- | --- |
| macOS | AppKit through the system JavaScript bridge |
| Linux | `wl-paste` on Wayland or `xclip` on X11 |
| Windows | Unicode text, PNG and bitmap images. Rebind the terminal's own paste shortcut if it intercepts Ctrl+V. |

Clipboard reads run in the background with a four-second timeout and fall back to text. Ordinary paste uses bracketed paste. Use `/attach` if a clipboard helper is missing.

### Image budgets and recovery

Under `[images]`, `max_source_bytes` applies per input file, including [ACP uploads](acp.md#image-input). It defaults to 16 MiB and can be set up to 64 MiB. The decoder accepts up to 64 million source pixels. Clara resizes the model copy to fit `max_pixels` and `max_dimension`, which default to 64 million pixels and a 2048-pixel longest side.

Set a positive `max_attachments` or `max_total_bytes` to limit the count or combined normalized bytes per submission. Omit either setting or use `0` or `-1` to disable that limit. The composer counts stored sizes as you add images. On submission, steering or follow-up, Clara verifies the files and applies the current settings. It reuses compatible images byte for byte, including JPEGs. Lowering the input limits leaves previously saved images available for recovery and replay. The separate 16 MiB threshold for media in conversation history triggers context compaction.

A model without image support rejects new attachments and blocks submissions with images in the draft. You can still switch to that model with images in your history. Its requests replace historical images, including file and MCP tool images, with an omission notice. Switching back to an image-capable model restores image input from the original history. On a vision model, call `view` directly with `{"path":"shot.png"}` or run `image(await tools.view({path:"shot.png"}))` in Code Mode. Each call opens one image. Alternate `text()` and `image()` to [compare several images](../../pkg/codemode/README.md#compare-images) with individual labels. Resuming the session preserves that order. `read` only returns text and directs image requests to `view`. The same policy applies to main agents, subagents, Plan, Review, and ACP.

Clara stores normalized images by content hash under `attachments/` in the application data directory. SQLite checkpoints and transcripts store attachment references. Recovery, forks, and prompt rewind use the stored copies. Missing or corrupt blobs produce explicit errors. Clara reconstructs standard model media parts for requests. Public Go packages use these media parts independently of the storage layout. Compaction uses image descriptions and findings while retaining original transcript attachments for replay and branching. For a file-copy backup, exit all Clara processes first, then copy `sessions.sqlite3` and `attachments/` together.

## Files and Git

Paths resolve from the current directory. `..` reaches the parent, `/` is the system root and `~/` expands to your home. Reads, edits and overwrites follow symlinks. Moves and deletes act on the link. Use `edit` to replace unique text and `write` to create or fully overwrite a file. In a [batch edit](core.md#read-and-edit-files), every `oldText` must identify a separate region of the same original file. If any match is ambiguous or missing, the whole file stays unchanged.

Code Mode exposes directory and transfer tools under `files`. Use `await tools.mkdir({path: "build/out", parents: true})` to create missing directories. With `tools.copy({from, to})` and `tools.move({from, to})`, supply the exact destination path. An existing destination fails the call unless you pass `overwrite: true`. This replaces the entire destination of the same kind, including any directory entries absent from the source.

`/diff`, `/review` and the branch indicator use go-git. Each Git section returns up to 24 KiB per page to keep individual previews small. Use n/p in `/diff` or follow the byte offsets from `review_changes` until the last page. There is no cumulative byte, worktree entry or ignore rule count limit.

Individual files still show a notice when a staged or unstaged patch involves a file over 1 MiB or an untracked file exceeds 128 KiB. Open the file directly to read its content.

Search includes ignored files and nested worktrees. Recursive walks skip `.git` entries unless targeted directly. `include_ignored` is accepted for compatibility. Use `*.go`, `**/*.go`, `?` or character classes for glob filters. For example, `grep` with `{"path":"internal","query":"cursorPosition","include":["*.go"]}` looks for a literal string in Go files. Check diagnostics for incomplete searches. `fs_instructions` finds project rules.

## Background commands

Use `shell` for a command that should finish before the agent continues. For interactive work the agent can open a [shared terminal](terminals.md) in [Code Mode](../../pkg/codemode/README.md). You and the agent can use the same shell, including its working directory, exported variables and running programs.

| Command | Action |
| --- | --- |
| `/terminal` or `/terminal list` | List windows, their openers, directories, status and unread output. |
| `/terminal open` | Start a shell and attach to it as `Terminal N`. |
| `/terminal rename WINDOW [NAME...]` | Set a custom name. Omit the name to restore the numbered label. |
| `/terminal attach WINDOW` | View the live terminal and send keyboard input, including Ctrl+C, to the foreground program. |
| Ctrl+] | Return to the conversation and leave the shell running. |
| `/terminal capture WINDOW` | Show the visible screen without taking control. |
| `/terminal restart WINDOW` | Replace an ended shell with a fresh one. |
| `/terminal close WINDOW` | Terminate the shell and its foreground program and remove the window. |
| `/terminal close-all` | Terminate all running windows in this session. |

Use the displayed number, name or terminal ID for `WINDOW`. When renaming a window whose current name contains spaces, use its number or ID. A live window follows the attached terminal size. Detaching or interrupting a model turn leaves the shell running. Use `clara-code resume ID` and attach again after restarting Clara Code. The local PTY host must still be running to resume a live process. A machine restart ends it.

### Shell selection

On macOS and Linux, the command tool and interactive windows use `$SHELL` or fall back to `/bin/sh` when the variable is empty. A single command uses `-lc`. An interactive window uses `-i`.

On Windows, the local command tool looks for PowerShell 7 on PATH, then Windows PowerShell 5.1, then Command Prompt. Clara reports the selected shell to the model. The shell that launched Clara can differ from the tool's shell. With the Command Prompt fallback, choose a drive-backed working directory. For stdio ACP and MCP, configure the server executable and arguments directly. A batch shim can be invoked through an explicitly configured `cmd.exe`.

## MCP connections

Watch the startup line for the server name and attempt count. An optional failure produces a warning. Failure of a `required = true` server prevents the session from opening. Use `/mcp` to inspect connection results and tool counts. [Configure MCP](configuration.md#mcp-servers)

In [Code Mode](../../pkg/codemode/README.md), use `return await api()` to find server namespaces. Grant a child a specific service with a selector such as `tools: ["mcp__repo"]`. A script sees a fixed catalog. The next model request picks up changes advertised by the server.

## Web search and fetch

[Configure a search provider](configuration.md#web-search-and-fetch) to give the agent `web_search`. Enable `web_fetch` separately to open an individual result.

## Delegated tasks

The following controls apply to an agent managing children. In ordinary use, ask Clara to delegate a specific investigation and inspect the activity log.

Code Mode exposes `clara__subagent` in both clients. Use `return await api("clara__subagent")` to inspect its current tools. The main agent can spawn, send, read an answer, list agents, update a running or idle agent and stop or archive it. Changes apply at the next model request. Children can send, inspect answers and list agents. A waiting `send` or `spawn` returns the answer to its caller. An asynchronous assignment reports back by message. `once` waits and archives the child. Sending to an archived agent restores it. Child history and answers remain available when reopening a session. See [structured replies and recovery](core.md#code-mode-subagents).

A child inherits the applicable role permissions. Select direct tools or namespaces with `tools`, use `["codemode"]` for messaging and discovery, or `[]` for an answer-only task. `context: "fork"` copies the conversation before the current turn. `location.folder` selects a working directory in the host workspace. Use `null` on update to restore inherited settings.

For local tasks, set `reasoning` on `tools.clara__subagent__spawn` to a level supported by the child's model. Use `tools.clara__subagent__update` to change the level for the next request or set `reasoning: null` to restore the ordinary selection.

Without an explicit level, general tasks use the saved ordinary Agent or Plan level for the current mode. Selecting a model explicitly uses its configured default for general tasks. Explorers and reviewers use the saved Plan level when supported, otherwise the selected model's default.

Clara delegates only when authorized by the user or applicable instructions. For [external ACP roles](acp.md#use-an-external-acp-agent), scripts use the `agents` namespace. Task names in that backend allow up to 100 lowercase ASCII letters, digits, or underscores, as in `repo_survey`. Each task needs a role and a complete brief. Children start with an empty conversation unless a history fork is requested. In Agent mode, `general` can implement changes and run commands. `explorer` and `reviewer` inspect files read-only without Shell. Plan mode authorizes investigative delegation. All three roles inherit the current mode on assignment and follow-up and can use Shell and SSH during planning. `/review` stays read-only. External ACP agents receive the mode instructions as text and enforce their own tool permissions.

For task controls available through `return await api("agents")`, the optional `display_name` labels a task in the activity log. Local agents have paths such as `/root/backend`. Send findings to `parent`, address a running sibling by path, or omit the target of `tools.wait_agent` to collect the next local message or completion.

`tools.spawn_agent` returns a task ID for subsequent controls. `tools.subagent_task` waits for one result and keeps the child open. Set `timeout_ms` in milliseconds. After a timeout the child keeps running, so use `tools.list_agents` to check its state and wait again. Use `tools.send_message` to steer running work, `tools.followup_task` to continue finished work, and `tools.interrupt_agent` to interrupt work while keeping the session. Read and verify the result before calling `tools.close_agent`, which ends the task and its descendants. Filesystem changes remain shared.

Assignments can cite a source message with its `turnId:sequence` in the current session. Source kinds separate proposals, user decisions, corrections and questions. A revision goes to the selected task. Task status includes received and consumed revisions. A queued external ACP instruction waits for a subsequent prompt. If the preceding prompt fails, unconsumed revisions remain visible. Reconcile them explicitly before a follow-up. Previously unconfirmed revisions are retained separately.

For an assignment with acceptance criteria, inspect its versioned report. Retrieve long results with `read_output`. Check the files, formats, tests and latest user instructions, then use `tools.wait_agent` with `review` to record evidence in criterion order. A missing check stays unverified. A `needs_work` report can be referenced once as `rework` on the original child's `tools.followup_task`. Inspect the new result separately. Local tasks and external ACP connections are process-scoped. After interruption, inspect recorded activity and files before continuing.

## Terminal behavior

Clara keeps output on the main terminal screen. On a resize it reflows messages, questions, menus and drafts. If a change reaches into scrollback, Clara clears the screen and replays the conversation. The terminal controls how much scrollback it retains. A narrow Markdown table switches to labeled records if a column would have fewer than eight cells. Use `markdown = false` under `[tui]` for raw markup.

Clara requests the Kitty keyboard protocol. For Shift+Enter in tmux, use `set -s extended-keys on` in a terminal that reports extended keys. The native cursor follows edits and IME composition, including wide characters and emoji. The terminal title shows the project, activity and `Action Required` when waiting for input. For VS Code tabs, set `terminal.integrated.tabs.title` to `${sequence}`.

### Progress and tool output

While Clara waits for the model, an animated indicator and a short activity label appear above the composer, including during plan execution. Streaming reasoning, tool calls and reply text take their place.

While a tool runs, the interrupt shortcut appears next to its elapsed time when space permits. Parallel calls share one shortcut on the last running tool. Approved plan execution and Persistent turns show one timer at the right end of the status line below the composer. A standalone Persistent turn starts its own timer.

An approved plan accumulates execution time across runs, including verification. Pauses, timed sleeps and time between runs are excluded. Clara saves the total at each checkpoint, so continuing a plan after reopening the session resumes the saved count. The completion line shows the total in parentheses and keeps it in history. Older completions without a recorded total omit the time.

While reasoning streams, a single animated line above the composer follows the newest text. Press **Ctrl+O** to show saved reasoning and expand [tool executions](terminals.md#single-commands-and-execution-steps) across the conversation. Press it again to hide past reasoning and return to compact tool previews. Code Mode previews use up to four lines. Green indicates success and red indicates failure. Shell records show nonzero exit codes.

If a stream ends early, Clara shows the retry count, delay and redacted reason. A retry replaces only the interrupted step's partial reply. Earlier steps and tool results remain. If retries run out, the partial reply stays visible and Clara restores the failed prompt to an empty composer.

## Local time and timestamps

The UI formats local date-times using `time.DateTime` (`YYYY-MM-DD HH:mm:ss`) and dates as `YYYY-MM-DD`. `/status` shows the local time and time zone, as determined by the process's system settings and `TZ`. If the region name is unavailable, the UI shows the UTC offset. Main agents, subagents, Plan, Review, and ACP receive the local date and time zone in a compact environment block. Clara checks them every step and sends updates when they change. The model uses the latest values for relative dates. Elapsed seconds and precise per-message send times are absent from the model context. The environment stays in the model-window checkpoint, separate from raw conversation and terminal replay. Compaction preserves the original meaning of historical dates and time zones.

Session, event, and background-terminal metadata use RFC3339 JSON timestamps with `Z` or an explicit offset and retain fractional precision. Clara preserves older records and session and terminal IDs. The time fragments in those IDs are identifiers. `stat.modified` uses RFC3339Nano. ACP logs include time zones and go only to standard error. Elapsed times and timeouts use durations. Formats such as PDF retain their own date specifications.

## Editor integration

[Connect an ACP-compatible editor](acp.md) or delegate a task to an external ACP agent.
