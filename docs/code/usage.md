# Work in the terminal

Start [Clara Code](README.md#quick-start) in the repository you want to change. A typical session begins with a question, continues with a reviewed plan, and ends with a patch you can inspect in the same terminal.

1. Ask *“Which code paths would need to change to add a new export format?”* in Plan mode.
2. Answer any questions and review the **Proposed Plan**. Approve it in the current conversation or start a fresh one for the work.
3. Run `/checklist` to see progress. Send an instruction with Enter to steer work in progress, or use `/follow TEXT` to queue it.
4. Inspect `/diff` and ask for a read-only `/review`. Return later with `clara-code resume`.

[Shortcuts](#commands-and-shortcuts) · [Models](#model-and-reasoning-selection) · [Sessions](#sessions-and-input-history) · [Files](#files-and-git) · [Background commands](#background-commands)

## Commands and shortcuts

Type `/` to browse commands. Move with ↑ and ↓, complete with Tab and confirm with Enter. Esc dismisses the menu without losing your draft.

| Action | Key or command |
| --- | --- |
| Submit input or steer an active turn | Enter |
| Insert a newline | Shift+Enter in terminals that support extended keys, or Alt+Enter / Ctrl+J |
| Switch between Agent and Plan | Shift+Tab, or `/agent` and `/plan` |
| Interrupt a turn | Esc or `/cancel` |
| View or stop background terminals, including during a turn | `/ps` or `/stop [ID]`. Omit the ID to stop all terminals present when called. |
| Edit a previous message and create a branch | Press Esc twice with empty input. Use Left/Right to select, Up/Down to scroll, Ctrl+T to toggle details, and Enter to confirm. |
| Create, resume, or fork a conversation | `/new`, `/resume [ID]`, or `/fork` |
| Clear the terminal and start a new conversation | `/clear`. The old session remains resumable. |
| View usage, configuration, or the working directory | `/status` or `/pwd` |
| View changes | `/diff`. Use Tab to switch staged, unstaged, and untracked views, and n/p to change pages. |
| Attach or manage images | Ctrl+V, `/attach <path>`, or Ctrl+G. Delete removes a selected attachment. |
| Search prompts and slash commands | Ctrl+R, then Up/Down to select and Enter to recall |
| Find a saved message and read later corrections | `/search TEXT`, Enter, then ←/→ |
| Sign in to Clara Cloud or switch instances | `/login [INSTANCE]` |
| Sign out and disconnect the device | `/logout` |
| Select a provider, model and reasoning effort | `/model`, `/model [--provider ID] NAME [EFFORT]` |
| Toggle proactive parallel delegation | `/ultra` |
| Toggle Ultra with verification and continued execution | `/persistent` |
| Review current Git changes without writing | `/review` |
| Inspect, compact, or fold model context | `/context`, `/compact`, or `/fold` |
| Turn the latest Plan mode reply into a proposal | `/propose-plan` |
| Browse execution checklist updates | `/checklist` |
| Pause, resume, or discard a plan | `/pause`, `/continue`, or `/discard-plan` |
| Queue follow-up instructions | `/follow TEXT` |
| View connections or manage skills | `/mcp` or `/skills` |
| Show help or exit | `/help`, `/exit`, or `/quit` |

## Agent and Plan modes

New conversations default to Plan. Press Shift+Tab or use `/agent` and `/plan` to switch. Both modes see the same tool catalog. During planning, Clara can search files, consult read-only MCP tools, delegate research and investigate with Shell or SSH. Plan instructions allow diagnostics, tests and builds that preserve source and task state. The host blocks dedicated write tools. File and shell operations use your OS permissions.

### Approve or revise a plan

If the last Plan reply is plain text, `/propose-plan` turns it into a proposal without another model call. Use ↑/↓ and Enter or keys 1–3 to choose where to run the plan or to keep planning. Esc leaves the proposal available.

Approval records `Please implement the plan.` and passes the full plan to the executing agent. Execution runs in Agent mode. To keep planning follow-ups, set [`disable_plan_mode_on_approval`](configuration.md#model-providers) to `false`.

Use `/checklist` during or after a run. Switch revisions with ←/→ and scroll with ↑/↓. Only the latest checklist expands in the transcript.

### Pause and resume

Use Esc or `/pause` to pause approved work. Switching off Plan mode manually during execution also pauses the workflow. Type `/continue` in either mode to resume after a pause or a blocker. If a newer proposal is waiting, approve it to replace the paused plan or discard it with `/discard-plan` first.

The mode, proposal and execution state survive a restart. A fork inherits the transcript and has its own workflow.

## Interactive questions

A group containing `request_user_input` ends the turn and pauses approved work with its checklist intact. With only `request_user_input_async`, work continues while you answer. Pending questions survive restarts.

| To | Use |
| --- | --- |
| Choose an option or supply your own | ↑/↓, a number, or free text |
| Edit the note on an option | Tab to edit, Esc to clear |
| Move between questions outside a text editor | ←/→ |
| Accept or skip the current question | Enter or Ctrl+S |
| Hide the group and keep the draft | Esc outside the note editor |
| Reopen pending questions | `/answer` |

Finishing the group sends one message containing the questions you answered. Skipping every question ends the group without starting a turn. You can send ordinary messages while the group is hidden.

## Using Clara Cloud

Run `/login cloud.example` and approve the request in your browser. Use the printed link if needed. The browser must reach the local callback. Esc cancels sign-in. Running `/login` again reuses the current login. A failed switch to another server leaves the previous login intact.

Code sends model inputs and tool results to Cloud and runs tools locally. Signing in alone leaves the computer offline in Cloud. To let Cloud agents access the machine, [run the device connector](../device-agent/README.md).

The terminal, CLI, ACP and device process share a login per data directory. Signing out through any of them or revoking the session in Cloud ends both types of access. If Cloud is unreachable, Code clears the local credentials and reports the remote failure. Your own providers remain available.

## Model and reasoning selection

Open `/model` to refresh the catalog. Choose a provider and model, then pick reasoning levels for Agent and Plan. Plan can inherit the Agent level. Esc returns to the previous screen and Ctrl+C cancels.

To select directly, supply the complete catalog key or Cloud alias. Without `--provider` Clara keeps the current provider. An optional effort applies to the active mode.

```text
/model coding high
/model --provider gateway coding
/model --provider clara-cloud test/model:v1 high
```

Choose **Current session only** to retain the selection on resume. **Set as user default** also writes [user settings](configuration.md#model-providers) for new sessions. Project-only mappings stay local to the session. If saving the default fails, the session keeps the choice.

Use `/status` to check login, capabilities and reasoning. Reopen `/model` to retry a missing catalog or `/login` to renew an expired login. Changes to models and reasoning appear as dividers when you send a prompt. The dividers survive resume and use no context tokens.

## Runtime modes

| Mode | What changes |
| --- | --- |
| Standard | Uses the saved reasoning settings and follows the active delegation instructions. |
| `/ultra` | Authorizes independent tasks to run in parallel when useful. The parent continues its own work and integrates results. |
| `/persistent` | Adds acceptance checks, independent verification and follow-up work until completion, a required decision or a blocker. |

Use the Agent step of `/model` or repeat the active command to switch back. Ultra and Persistent use the highest advertised reasoning level or the model default. Planning still requires approval. Keep Code running during timed waits. After a restart, reopen the session and use `/continue` in Persistent mode. A paused or blocked approved plan takes priority.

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

- **Sessions.** The first submission creates a record in `sessions.sqlite3`. Code upgrades that database in place and leaves legacy `sessions/` and `turns/` JSON files untouched. Each session has its own lock. Different processes can open different sessions in one project. Closing a session ends its children and shell processes.
- **Original messages.** SQLite stores new submissions, accepted steering and follow-ups, form answers, visible assistant responses, questions and proposed plans alongside their turn. Each submitted message in a batch keeps its own position. Supplied history stays out of the submission. A plan approval records the action. The injected plan, private reasoning, tool arguments and discarded retries stay out of message search. Images retain their references. Forks share earlier turns, including late input. Deleting a turn removes its saved messages.
- **Recall.** `history.jsonl` holds up to 1,000 entries and 4 MiB across sessions. Records include `session_id`, RFC3339 `ts`, text, kind and optional attachment references. Code expands command abbreviations, collapses adjacent duplicates and omits `/clear`. Writes use a process lock and atomic replacement. Malformed entries produce a warning and valid entries still load.
- **Search.** Ctrl+R prefers consecutive matches and then recent entries. Enter recalls a draft with available images and skills. A second Enter submits it. Esc or Ctrl+C returns to the original draft. Remap `history_search` under `[tui.keymap.composer]`.

## Conversation search and context

Use `/search TEXT` for a case-sensitive literal search of saved user and assistant messages in this project. Choose a match and press Enter. Use ←/→ to read adjacent messages in that branch, including corrections that omit the search term. Use ↑/↓ to scroll, n/p for more pages of the same message and Esc to return to the selected result. Select **Next page** or repeat `/search` to advance through matches.

The agent can use `message_search` in the current session or with `scope: "project"`, then `message_read` to retrieve originals. These tools can read beyond the terminal's display excerpts. To keep individual results manageable, Code returns up to 20 hits or 8,192 Unicode code points per page. Follow the returned positions for more. See [search positions and coverage](acp.md#conversation-search-and-context).

**Partial** marks a published fragment from an unfinished response. Earlier versions may have kept only a display excerpt. Code identifies a known cut as **truncated** and unverifiable completeness as **unknown**. An incomplete history can omit a match. Missing image files retain their names and references and appear as unavailable.

`/context` displays the prompt, up to 20 recent history messages, tools and estimated usage without a model call. `/fold` keeps the latest complete exchange in working context. `/compact` requests a summary. Both leave earlier messages available for search and replay. [How context works](prompts.md)

## Skills

Type `$` at a word boundary, filter by name or description and press Enter or Tab to insert a skill. Shell variables such as `$HOME` stay literal. Arrow keys and Delete treat a mention as a unit. The agent reads the selected definition with `read_skill` and supporting files with `read_skill_resource`.

Use **Enable/Disable Skills** in `/skills` to toggle entries with Space or Enter. Code saves the choice by canonical file path in `skills-state.json`. The nearest definition wins even when disabled. The next request refreshes discovery for the main agent, children and ACP. Toggling a definition leaves file access and previous messages unchanged. [Skill locations](configuration.md#rules-and-skills)

### Create a skill from a successful workflow

1. Open `/skills` and choose **Create from conversation**. Select one completed turn or use Space to mark several, then press Enter. Code uses the original visible requests and replies in conversation order. It needs complete replies from this branch. Attachments contribute filenames only.
2. Use Tab to edit the name, description and instructions. Replace one-off details with reusable steps. The name must be a single directory name. The skill catalog accepts up to 80 bytes for a name and 1,024 bytes for a description.
3. Press Enter to choose **Project** or **Personal** and review the preview. Esc returns to the previous step. Leaving the draft before confirmation creates no skill.
4. Press Enter on the preview to save a disabled `SKILL.md` under the project's `.agents/skills/` or the Code home directory's `skills/`. Choose **Enable skill** to make it available or **Close** to keep it disabled. Saving again with the same request ID returns the existing skill and preserves its activation state, even if another definition now shadows it. If the saved definition is replaced before activation, reopen the skills list.

## Images

Paste an image with Ctrl+V, drag a file, or run `/attach PATH`. Complete paths can be quoted, escaped, multiple, or `file://` URLs. Paths inside a sentence stay text. An invalid paste leaves your draft intact.

Move across an inline `[Image #1]` marker with the arrow keys or delete it as a unit. Ctrl+G shows filenames and dimensions. Submit images alone, alongside a prompt, as steering or in `/follow`. A failed submission preserves the draft.

| Platform | Clipboard support |
| --- | --- |
| macOS | AppKit through the system JavaScript bridge |
| Linux | `wl-paste` on Wayland or `xclip` on X11 |
| Windows | Unicode text, PNG and bitmap images. Rebind the terminal's own paste shortcut if it intercepts Ctrl+V. |

Clipboard reads run in the background with a four-second timeout and fall back to text. Ordinary paste uses bracketed paste. Use `/attach` if a clipboard helper is missing.

### Image budgets and recovery

By default, each submission allows any number of images and any combined normalized size. Configure positive limits with `[images].max_attachments` and `max_total_bytes`. Omit a limit or use `0` or `-1` to disable it. Clara shrinks decoded images to fit `max_pixels` and `max_dimension`, which default to 64 million pixels and a 2048-pixel longest side. The default source size limit is 16 MiB per image and the decoder accepts up to 64 million source pixels.

A model without image support rejects new attachments and blocks submissions with images in the draft. You can still switch to that model with images in your history. Its requests replace historical images, including file and MCP tool images, with an omission notice. Switching back to an image-capable model restores image input from the original history. `image_view` is available only with image-capable models. The same policy applies to main agents, subagents, Plan, Review, and ACP.

Clara stores normalized images by content hash under `attachments/` in the application data directory. SQLite checkpoints and transcripts store attachment references. Recovery, forks, and prompt rewind use the stored copies. Missing or corrupt blobs produce explicit errors. Clara reconstructs standard model media parts for requests. Public Go packages use these media parts independently of the storage layout. Compaction uses image descriptions and findings while retaining original transcript attachments for replay and branching. For a file-copy backup, exit all Clara processes first, then copy `sessions.sqlite3` and `attachments/` together.

## Files and Git

Paths resolve from the current directory. `..` reaches the parent, `/` is the system root and `~/` expands to your home. Results and Hashline headers use absolute paths. Reads, edits and overwrites follow symlinks. Moves and deletes act on the link. Creating a new file requires an unused path.

`/diff`, `/review` and the branch indicator use go-git. Staged and unstaged files over 1 MiB display a notice in place of a patch. For the full content, open the file directly.

Search includes ignored files and nested worktrees. Recursive walks skip `.git` entries unless targeted directly. `include_ignored` is accepted for compatibility. Use `*.go`, `**/*.go`, `?` or character classes for glob filters. For example, `grep` with `{"path":"internal","query":"cursorPosition","include":["*.go"]}` looks for a literal string in Go files. Check diagnostics for incomplete searches. `fs_instructions` finds project rules.

## Background commands

`/ps` shows commands owned by this session, including commands launched by children. `/stop ID` closes one. With no ID, it stops the terminals present when the command begins. Esc interrupts the turn or wait. Detached work lasts until stopped, until the session closes or changes, or until the process exits.

| Setting | Meaning |
| --- | --- |
| `yield_time_ms` | Milliseconds to wait for the next batch of output |
| `[tools.exec_command].yield_seconds` | Default wait in seconds |
| `timeout_seconds` | Optional total runtime, up to 86,400 seconds. Code has no total deadline when omitted. |

The terminal checks status every 500 ms without consuming output. The original command records the final state. Poll with `write_stdin` for unread data. The completion cache keeps up to 32 recent terminals and 1 MiB per terminal with head and tail previews. Recovery marks unfinished commands interrupted. Backends without `SnapshotProcess` require explicit polling and report that in `/ps`.

### Windows shell selection

The local command tool looks for PowerShell 7 on PATH, then Windows PowerShell 5.1, then Command Prompt. Clara reports the selected shell to the model. The shell that launched Clara can differ from the tool's shell. With the Command Prompt fallback, choose a drive-backed working directory. For stdio ACP and MCP, configure the server executable and arguments directly. A batch shim can be invoked through an explicitly configured `cmd.exe`.

## MCP connections

Watch the startup line for the server name and attempt count. An optional failure produces a warning. Failure of a `required = true` server prevents the session from opening. Use `/mcp` to inspect connection results and tool counts. [Configure MCP](configuration.md#mcp-servers)

## Web search and fetch

[Configure a search provider](configuration.md#web-search-and-fetch) to give the agent `web_search`. Enable `web_fetch` separately to open an individual result.

## Delegated tasks

The following controls apply to an agent managing children. In ordinary use, ask Clara to delegate a specific investigation and inspect the activity log.

Clara delegates only when authorized by the user or applicable instructions. Task names use up to 100 lowercase ASCII letters, digits, or underscores, as in `repo_survey`. Each task needs a role and a complete brief. Children start with an empty conversation unless a history fork is requested. In Agent mode, `general` can implement changes and run commands. `explorer` and `reviewer` inspect files read-only without Shell. Plan mode authorizes investigative delegation. All three roles inherit the current mode on assignment and follow-up and can use Shell and SSH during planning. Standalone `/review` stays read-only. External ACP agents receive the mode instructions as text and enforce their own tool permissions.

The optional `display_name` labels a task in the activity log. Local agents have paths such as `/root/backend`. Send findings to `parent`, address a running sibling by path, or omit the target of `wait_agent` to collect the next local message or completion.

`spawn_agent` returns a task ID for subsequent controls. `subagent_task` waits for one result and keeps the child open. Set `timeout_ms` in milliseconds. After a timeout the child keeps running, so use `list_agents` to check its state and wait again. Use `send_message` to steer running work, `followup_task` to continue finished work, and `interrupt_agent` to interrupt work while keeping the session. Read and verify the result before calling `close_agent`, which ends the task and its descendants. Filesystem changes remain shared.

Assignments can cite a source message with its `turnId:sequence` in the current session. Source kinds separate proposals, user decisions, corrections and questions. A revision goes to the selected task. Task status includes received and consumed revisions. A queued external ACP instruction waits for a subsequent prompt. If the preceding prompt fails, unconsumed revisions remain visible. Reconcile them explicitly before a follow-up. Previously unconfirmed revisions are retained separately.

For an assignment with acceptance criteria, inspect its versioned report. Retrieve long results with `read_output`. Check the files, formats, tests and latest user instructions, then use `wait_agent` with `review` to record evidence in criterion order. A missing check stays unverified. A `needs_work` report can be referenced once as `rework` on the original child's `followup_task`. Inspect the new result separately. Local tasks and external ACP connections are process-scoped. After interruption, inspect recorded activity and files before continuing.

## Terminal behavior

Clara keeps output on the main terminal screen. On a resize it reflows messages, questions, menus and drafts. When rebuilding scrollback, it restores up to 1,000 wrapped rows. A narrow Markdown table switches to labeled records if a column would have fewer than eight cells. Use `markdown = false` under `[tui]` for raw markup.

Clara requests the Kitty keyboard protocol. For Shift+Enter in tmux, use `set -s extended-keys on` in a terminal that reports extended keys. The native cursor follows edits and IME composition, including wide characters and emoji. The terminal title shows the project, activity and `Action Required` when waiting for input. For VS Code tabs, set `terminal.integrated.tabs.title` to `${sequence}`.

### Progress and tool output

The activity line shows elapsed time, the current operation and how to interrupt it. A tool record updates in place with output and status. Green means success and red means failure. Shell records include exit codes. Long previews show the beginning and end. Completed runs over 60 whole seconds and compactions report their duration.

If a stream ends early, Clara shows the retry count, delay and redacted reason. A retry replaces only the interrupted step's partial reply. Earlier steps and tool results remain. If retries run out, the partial reply stays visible and Clara restores the failed prompt to an empty composer.

## Local time and timestamps

The UI formats local date-times using `time.DateTime` (`YYYY-MM-DD HH:mm:ss`) and dates as `YYYY-MM-DD`. `/status` shows the local time and time zone, as determined by the process's system settings and `TZ`. If the region name is unavailable, the UI shows the UTC offset. Main agents, subagents, Plan, Review, and ACP receive the local date and time zone in a compact environment block. Clara checks them every step and sends updates when they change. The model uses the latest values for relative dates. Elapsed seconds and precise per-message send times are absent from the model context. The environment stays in the model-window checkpoint, separate from raw conversation and terminal replay. Compaction preserves the original meaning of historical dates and time zones.

Session, event, and background-terminal metadata use RFC3339 JSON timestamps with `Z` or an explicit offset and retain fractional precision. Clara preserves older records and session and terminal IDs. The time fragments in those IDs are identifiers. `stat.modified` uses RFC3339Nano. ACP logs include time zones and go only to standard error. Elapsed times and timeouts use durations. Formats such as PDF retain their own date specifications.

## Editor integration

[Connect an ACP-compatible editor](acp.md) or delegate a task to an external ACP agent.
