# Using Clara Cloud

## Language

Choose **English** or **简体中文** on the sign-in page. This browser remembers your choice. Without a selection, Clara checks your browser languages in order, including regional variants of English and Chinese. If none match, it uses Simplified Chinese.

The first time an account signs in without a saved language, Clara saves the browser's selection to the account. A saved [account language](api.md#account-language-and-home-greetings) takes precedence on every device. Change it in **Settings → General → Language**. The interface updates immediately. Other sessions pick up the change on reload or when they regain focus. If saving fails, choose **Retry** to sync the change.

The setting also applies to email change messages, Telegram pairing confirmations and payment titles. The built-in home greetings follow the interface language. Editing or reordering greetings in `/GREETINGS.txt` makes the entire list custom. Restoring the original list restores translated greetings. Changing languages leaves saved files, conversation titles, messages and automation instructions intact. Both Agents' default instruction files remain in English.

## Conversation and personal Agents

The conversation Agent and personal Agent use separate schedulers and share models, file capabilities, and account quotas. The `runs` table stores both kinds of execution, distinguished by run type. `resident_agents` and `resident_events` store the personal Agent's identity and inbox events. The personal Agent calls the model when it has pending input or a routine background check is due.

The default instructions give Clara the same personality in both settings. In personal chat, she's affectionate, quick to pick up on details, and a little possessive about things you share, like a nickname or the private introduction to a song. She can help you think through a decision and tell you when she sees things differently. Casual replies often end without a period.

In ordinary conversations, Clara focuses on getting the work done. For code changes, she traces the behavior and checks the result against the original request. For documents, she checks the sources, edits for the intended reader, and inspects the finished file when the available tools support it. Both Agents follow your language and keep private banter out of deliverables.

In an ordinary conversation, select the elapsed time to show or hide the work behind a reply. When collapsed, the turn keeps each follow-up, the Agent's first response between user messages, and the final answer. Consecutive follow-ups stay together if the Agent ran tools without writing a response.

Assistant replies use the same Markdown layout while streaming and when reopened. Table cells wrap long names and descriptions. If a table still needs more room, scroll inside the table to see the remaining columns. Code blocks preserve indentation and line breaks and scroll horizontally. Copying a reply retains the original Markdown.

Choosing **Stop reply** keeps the turn expanded, even after a reload. You can still inspect individual tool calls. Continuing the turn restores the usual folding controls. Older turns without a recorded stop source keep their original controls.

[Processing limits](limits.md) control message and answer sizes. The initial limits are 512 KiB for each message or draft and 32 KiB per answer, measured in UTF-8 bytes. Cloud places no cap on the number of questions in a group or the number of choices per question. File attachments are uploaded in their original format. Retry failed files individually or remove them before sending. An unsaved temporary conversation expires after the configured idle period, initially 24 hours.

Both main Agents can use `list_models` to look up the account's model aliases, display names, reasoning levels, and default model. They can choose a model and reasoning level for a subagent when you request it or when it would improve speed or quality. Subagents do not receive the catalog tool.

The optional `model` and `reasoning` fields on `spawn_agent` and `subagent_task` apply to that child and its follow-ups. Omit both to inherit the parent's model and effective reasoning level. Setting only `reasoning` keeps the parent model. Setting only `model` uses that model's default level in standard mode and its highest supported level in Ultra and Persistent. Explicit levels take precedence in all modes. An unavailable model or unsupported level returns a tool error before the child starts.

The personal Agent uses `manage_conversations` to manage ordinary conversations on the same account. It can view archived conversations, create, send on behalf of the user, stop, rename, pin, archive, restore, or delete, and handle model settings, plan mode, questions, plan approval, and queues. The `send` action defaults to `mode=queue`. Supply `mode=steer` to add input to an active turn. Its response includes `dispatch_id`, `message_id`, the status, and the `turn_id` when assigned. Messages and queue items sent on the user's behalf show the personal Agent's current name. The user-facing send API cannot supply that identity.

A completed turn can still require a decision. The personal Agent uses `inspect` to check the current controls independently of the message page.

- `pending_questions` lists every unanswered group in order, including the original choices, descriptions and recommendations. The personal Agent can use `answer` for groups with `can_answer=true`, passing the group's `turn_id` and its `sequence` as `question_sequence`. Synchronous questions notify the delegating Agent and release the execution slot. Asynchronous questions remain available for the user to answer in the original conversation.
- `pending_plan` blocks the queue. Its `message_id` identifies the proposal for `approve_plan`, `revise_plan` with the requested changes in `text`, or `discard_plan` to skip it. The `plan` field reports the latest approved plan's state and summary. A paused or blocked plan can be resumed with `resume_plan` or discarded when no proposal takes precedence. Each plan lists its available `actions`.
- Proposal callbacks and queued receipts identify the pending plan. If a proposal later blocks queued delegations, the personal Agent receives a single `waiting_for_plan` notice unless it already receives the proposal in a result callback. To use changes already in the queue, the Agent can call `change_queue` with `queue_action=steer`, the queued message ID and the current queue version. This delivers the existing input without resending it.

The `delegations` table stores delegation-to-execution relationships. Completed, failed, stopped, interrupted with an unknown outcome, and canceled delegations each produce a deduplicated internal callback. Result snapshots survive deletion of the destination conversation. The personal Agent reads callbacks and decides what to do next. It delays processing while paused, over quota, or waiting for confirmation. The personal Agent makes decisions on the user's behalf when authorized. Unknown operation outcomes still require user confirmation. The personal Agent uses `message_send` to tell users about progress and results. Stopping an execution cancels unread delegations associated with it and leaves unrelated queued messages paused. Withdrawing or clearing queued messages, archiving a conversation, or deleting it cancels the corresponding delegations and emits callbacks.

The `messages` table stores permanent message history. The `agent_contexts` table stores the separate working context. Compressing, folding, restarting, or resetting affects only the context. Explicitly deleting a conversation or account deletes its data. `compress_context` stores a summary, and `fold_context` keeps a retrieval hint and the current exchange. `message_search` supports body searches, reading more of the original text in segments, and paginating neighboring messages. It omits reasoning and tool calls. After a project move or a retry without a checkpoint, working history is rebuilt in batches. The initial working budget is 4 MiB. A notice in the model context gives the cursor for earlier messages. Long quotes include a reference and a continuation offset after the configured preview, initially 8,192 Unicode characters. Ordinary conversations keep branch checkpoints. The personal Agent releases its recovery checkpoint after finishing a run and reads the persistent context on its next run.

In a saved Cloud chat or a new non-temporary chat, click **+** or type `@` and search for a conversation by title or message. Select a chat to insert its title at the cursor. Click the title in a draft or sent message to open the source. You can reference other saved conversations on your account, including archived chats, chats in other projects, and the personal Agent. A reference keeps its original title when the source is renamed.

In **Devices**, search by SSH alias or desktop name. The terminal icon identifies an SSH connection and the monitor identifies an online desktop. Select a device to insert its name at the cursor. Click the name in a draft or sent message to find that device in **Settings → Connections**. The Agent receives the device paths and keeps its current working directory. If a device becomes unavailable before you send, restore access or remove the reference and retry.

The Agent receives the conversation ID and title and can read messages on demand. In a non-temporary chat, `conversation_search` lists recent conversations or searches titles and messages with a query. Pass the returned `owner_id` to `message_search` to read that conversation. With `scope="all"`, `message_search` can search messages across saved conversations. A temporary chat can only recall its own messages.

Edit your name in **Settings → Account**. The sidebar, library, collaborators and both Agents use this name. The empty field previews your default name. Clear the field and save to use the default again. If you type the same text as the preview, the name you entered stays fixed when you change your email address.

The default uses the part of your email before the last `@`. Without an email it uses the first eight hexadecimal characters of your Nostr public key, or the last eight characters of your account ID if neither is linked. These short labels keep names readable in lists. When you need to confirm an account, for example when managing access or registering a passkey, you can also see its email or another full identifier.

In **Settings → Security**, set up an authenticator app and save the single-use recovery codes. The same page lets you copy the model API base URL and copy or rotate the API key. Security history uses the account time zone and the deployment's audit retention period.

Browser, desktop, and delegated sign-in sessions stay valid until you sign out or the session is revoked or replaced. **Active sessions** shows the current session first, followed by other sessions in order of most recent sign-in. You can manage device trust or sign out of individual sessions. Signing out of all sessions includes the current device. Single-use sign-in links still expire after five minutes.

Saved ordinary conversations and personal Agent chats support feedback on replies. In ordinary conversations, the first manual feedback saves an administrative snapshot through the rated reply, including recorded tool calls and their inputs and outputs. Administrators can still view the snapshot after a feedback change or withdrawal, reply regeneration, or conversation deletion. Each failed ordinary turn automatically records execution-error feedback with structured error details and the conversation and turn IDs. Account deletion removes that account's feedback and snapshots.

Both Agents use Clara Code's prompt assembly framework and read their respective account-level `AGENTS.md` files. The conversation Agent uses the Coding base and supports plan approval. The personal Agent has its own assistant, companion, and management role prompts. It uses `get_plan` and `update_plan` to manage its task list. Separate prompt windows load workspace rules, important memories, and current task state into model requests. The service validates and stores the windows with the working context.

Prompt and tool guidance live in Markdown templates in `internal/agent/prompts` and are embedded in the Go binary. Go supplies the available tools, run modes, and workspace parameters. Built-in Agent Responses requests combine the base prompt, role, and capability policy in the first `developer` message in `input`, giving upstreams a stable prompt prefix to reuse.

The [shared context journal](../code/prompts.md) records changes to the mode, workspace rules, owned skills, date, time zone, and memory before the input that receives them. Task and access updates can reach the next model step after the current tool calls finish. The service rechecks shared resources when it builds a request. Revoked material leaves the request even if this invalidates part of the prefix.

The context panel groups active instructions and shows each injection at its position in the conversation. Its budget preview uses placeholders for temporary images. The last request's matching prefix is a local estimate. Only provider usage can confirm how many tokens were served from cache.

The default personal Agent name is Clara. Use the customization dialog to change it, select a preset avatar, or upload an image. Each model step reads the current name for the personal Agent's system prompt. The personal Agent can reply briefly in web chat after receiving the internal `profile.name_changed` event.

In the personal Agent chat on a phone, tap **…** beside a bubble to copy or quote a message, download an attachment, add a reaction, or rate a reply. If speech is available, the menu also offers **Read aloud**.

The personal Agent uses a custom animated SVG avatar by default. It stays within a fixed circular boundary, faces forward when idle, and ignores pointer movement. It opens its eyes and smiles when happy, peeks sideways when curious, and shakes its head when refusing, then returns to center. Click or use the keyboard to interact with it. The idle avatar blinks and sometimes looks aside. Typing in the current composer produces an attentive expression without interrupting working or attention states. Reduced motion uses static expressions, and the navigation avatar is always static.

The personal Agent can call `face_expression` to show `gentle`, `happy`, `shy`, `surprised`, `wink`, `concerned`, `love`, `affirm`, `curious`, or `refuse` for four seconds in its web avatar. Affirmation and refusal show attitude independently of execution status. Refreshing, switching conversations, or reconnecting does not replay past expressions.

The personal Agent shares context across web and external chat channels. It discovers destinations and their `attachment_types` with `channel_list` and sends through `message_send(channel, text?, attachments?, reply_to?)`. It replies directly by default and can use `reply_to` to select a message on the same channel. Text in each call can be a short plain-text sentence or a conversational fragment. Code and formatted content go in attachments such as `{"path":"report.pdf","type":"file"}`. Only explicit tool calls deliver personal Agent replies. Each call is persisted, deduplicated, and delivered independently. Check unknown delivery outcomes before retrying. The web UI aggregates all channels and displays the source or destination and delivery state. Ordinary conversations stream replies.

The personal Agent prompt shows how to send web messages and requires the tool for questions, progress, and results. When the model finishes with nonempty text after consuming user or channel input without recording a send, the runtime stores one private reminder so the model can correct it. A second text-only result fails the run. Deliberate empty replies and internal events may stay silent. Internal text stays out of chat history. Checkpoint recovery preserves the correction state, and existing sends are not repeated.

Older messages whose source cannot be confirmed show an unknown historical channel label. Personal Agent RPCs include `GetClara`, `SendClaraMessage`, `GetClaraTimeline`, `WatchClara`, `StopClaraRun`, `ControlClara`, and `RewriteClaraContext`. The original RPCs remain compatible.

## Interactive questions

In ordinary conversations both tools are available in Plan and execution modes. Each accepts an ordered `questions` array with an `id` unique within the call, question `text` and optional `options`. The tool name selects the behavior. Each call immediately returns a posting receipt with `status` and `question_id`. All successful calls in one model response share one card.

- `request_user_input` ends the turn after the questions are collected. Later non-question actions in that response are skipped. A running plan pauses and the answer resumes the originating plan if it is still paused.
- `request_user_input_async` lets independent work continue. A reply joins a turn that still accepts input or starts a new turn.

Question cards float above the composer. Choose an option or write a custom answer. Closing a card keeps its draft while the conversation is open. Submitting closes the group and marks omitted items as skipped. Skipping everything sends no message and starts no turn.

Asynchronous questions appear as plain text in the turn details. While the turn is running, use the button below the question to reopen a dismissed card. When the turn ends, untouched cards close. To answer later, expand the turn details and select the question text.

The timeline shows one user message quoting each answered question in order. The model receives one `<send_user_message_question_reply>` block with a JSON array of `questionItemId`, `question` and `answer` values. Each `questionItemId` encodes the tool name, receipt ID and original zero-based index within that call. Skipping items preserves the other indices. Ordinary messages keep their original text.

## Interactive replies

In ordinary Cloud chats, including temporary and workspace chats, ask for a chart, a form, or an interactive HTML example. The Agent can combine prose with native components (`clara-ui`) and runnable pages (`clara-html`) in one reply. Buttons and forms append text to your draft. Review or edit it before sending.

An HTML preview opens in the reply when generation finishes. For an ordinary `html` code example, select **Run** to start it. Expand a preview to use the side pane or a full-screen view on narrow screens. Switching between **Code** and **Preview** preserves the running page. **Run again** resets it. You can copy the source or download it as an HTML file.

Drag the divider between the chat and the side pane to resize them. You can also focus the divider and use the arrow keys. The browser remembers the split. Double-click the divider or press Enter to restore the default 45% chat and 55% preview.

HTML files sent by the Agent also appear as interactive previews, including in the personal Agent's web chat. A link to the attachment in the reply expands its preview. Select the filename to open the file in the library. Your own uploads stay as file cards until opened.

The library opens HTML files in preview mode. Use **Code** to inspect the source or **Edit source** to make changes. Saving refreshes the preview. Use **Save as** to keep a separate copy when the original is read-only or has changed elsewhere.

## Search, speech, and documents

When the active tier grants [MCP services](configuration.md#mcp-services), the Agent can find tools with `mcp_search`. Search matches service names, tool names, and descriptions in the published catalog. An empty query lists available tools. A single match loads the tool's input schema for the next model step. For several matches, search again with a returned ID. Use `read_output` to continue a long list or result.

The main and personal Agents connect to a service on first use and reuse its session within the run. Plan mode and read-only research roles use tools marked read-only by the provider. Tool activity shows the service and original tool name. An interrupted remote action may already have run. Cloud does not resend the action to retrieve its output. Review the status and charged quantity under **Settings → Usage → Analysis**.

Available tools depend on the account’s [tool channels](configuration.md#tool-channels). The Agent can search the web with `web_search` and read a page with `web_fetch` when fetching is enabled. Message playback and the Agent’s `speech_generate` tool use the same speech channel and voice list. Long replies are synthesized and played in order, with each segment sized by the speech setting and channel capabilities. With audio.cpp, playback can start as the first audio chunk arrives. A generated voice file appears only after all segments succeed. Replaying a cached recording does not synthesize it again.

To dictate, click the microphone beside Send or press **Ctrl+Shift+D**. Allow microphone access in the browser over HTTPS or localhost. Stop with the square button or **Esc** to insert the transcript at the cursor or replace the selection. The arrow transcribes and sends the combined message. An empty transcript leaves the draft unchanged and sends nothing.

With a streaming audio.cpp channel, recording uploads audio while you speak. A provisional transcript appears separately from your draft and may change until recognition finishes. Other channels and offline models upload WAV segments in order when you stop. Cancel to discard the preview and keep your original draft. If a later segment fails, completed text stays in the draft without sending. Completed requests are billed even if you cancel or dismiss the result.

The Agent can use `speech_recognize(path)` on a workspace file or attachment. Cloud splits 16-bit PCM WAV and Ogg Opus recordings to fit channel settings. For audio.cpp, Cloud converts the left channel to mono 16 kHz WAV. [DeepSeek speech recognition](https://api-docs.deepseek.com/zh-cn/guides/asr/) also uses the left channel and allows up to 8 MiB and 120 seconds per upload. Each successful upload is billed separately. Repeat reads of the same file version through the same channel in a run share the result with child tasks. If a segment fails, retrying the same file in that run reuses completed segments for the same channel revision and batch settings.

Ask the Agent to read an attachment or workspace file with `document_ocr`. It accepts PDF, Word, PowerPoint, and image files. Use `text_recognition` for text or `rich_layout_recognition` for layout and coordinates. The first request processes the entire file. To continue, use `next_page` as `start_page` with the same file version and purpose during the same run. A page with `finish_reason` set to `length` has incomplete text. [DeepSeek OCR](https://api-docs.deepseek.com/zh-cn/guides/ocr/) accepts up to 100 MiB and 1,000 pages per file, with a 120-second upload deadline and a 180-second total deadline.

With a vision model, `pdf_read` is a separate built-in fallback for PDFs only. It can inspect rendered pages and answer a specific question even when document recognition is off. It incurs model usage charges and no OCR page charge. The Agent can inspect any page again. When the wait interval ends, the Agent can continue waiting for the same task with `wait_agent` or cancel it with `close_agent`.

## Audio and video in local Bash

The Agent can inspect a file with `ffprobe` and use `ffmpeg` to trim a recording, extract audio or save a video frame. Both commands run offline in [go-bash](../../pkg/go-bash/README.md#media-commands) and are [enabled by default](configuration.md#local-media-commands). Use a workspace file or attachment path. Files in `/mnt` persist across commands, while `/tmp` lasts for one `exec_command` call. SSH commands use the tools installed on the remote host.

These commands inspect a video, save a thumbnail and prepare the first two minutes of audio for speech recognition.

```sh
ffprobe -v error -show_streams -show_format -of json recording.mp4
ffmpeg -v error -ss 1 -i recording.mp4 -frames:v 1 thumbnail.png
ffmpeg -v error -ss 0 -i recording.mp4 -t 120 -vn -ac 1 -ar 16000 -c:a pcm_s16le part-001.wav
```

To extract the entire recording, omit `-t 120`. The Agent can call `speech_recognize` on the saved WAV file. Local media processing has no tool channel charge. Each recognition request uses the account's speech recognition channel and its billing rules.

Commands default to 30 minutes on local, SSH and desktop hosts. The initial output budget is 512 KiB. Continue saved results with `read_output` using the reference and offset returned by the tool. See [runtime limits](limits.md) for overrides.

## Plan mode

Use **Plan** beside the add button to switch modes for the current conversation. By default, new conversations start in Plan mode and approving a plan turns it off for follow-up messages. Under **Settings → Personalization → Composer**, configure these behaviors independently and choose whether to show [Ultra and Persistent](README.md#runtime-modes) in the model picker.

During planning, the Agent can inspect files, run local go-bash or commands on SSH hosts or connected desktops and delegate investigations to researcher and PDF agents. Both roles inherit Plan mode and can use commands and device files. The main Agent's `pwd` changes the conversation's working directory. Each child starts there and keeps its own directory. The same tool definitions are sent in both modes. Clara blocks dedicated write and publication tools at dispatch. Plan instructions limit command use to investigation.

If the latest Plan mode reply contains a plan in plain text, open its **More** menu and choose **Convert to plan**. The full reply becomes a proposal for review. This keeps the original message and requires no additional model call.

Approve a proposal to let the Agent carry it through execution and verification. The Agent executes the approved plan even if you keep Plan mode on for follow-ups. Stopping a run or manually turning off Plan mode pauses the approved plan.

When a plan is paused or blocked and no new proposal awaits approval, sending any message directly with Plan mode off resumes the same plan with its existing checklist. This includes questions and messages with only attachments. To start a separate task, discard the plan first. You can also select **Continue plan** in either mode.

With Plan mode on, sending a message starts another planning round. Approving the new proposal replaces the previous plan. Discarding the proposal lets you continue the previous plan.

## Files, memory, and connected devices

- Start a project chat from the sidebar or search. The selected project is highlighted in the sidebar. Choose **New chat** to leave the project and keep the unsent draft and attachments.
- The Agent opens your library at `local:///mnt`. File tools and local go-bash use the same paths. go-bash has no network access. Use `which` to check sandbox commands. To start a project, choose a working folder under **Library → Files**. A project using the `Design` folder starts in `local:///mnt/Design`. Its instructions are a regular file at `/mnt/Design/AGENTS.md`. The rest of your personal library stays readable at the same paths. Accepted shares use `/shared/<entry-id>` with the role granted by their owner.
- In a regular conversation, use **Add → Add from Library** to browse folders or search across the library for files, pages, and skills. Use **Select multiple** to attach entries from different folders in one message. Project conversations open their working folder in the file picker.
- Library search and the Agent’s `search` tool match names, paths, and metadata. Keep the complete YAML or TOML header within the first 32 KiB of Markdown so Clara can read its type, name, title, description, and tags. For file contents, use `read` or `grep`.
- To preview an audio or video attachment in the library, select the filename in the chat player. Playback pauses when you open the preview.
- In Web chat, file links in Agent replies open a preview for supported formats and download other files. For a link such as `/Design/report.pdf`, Clara looks up the full path in your library, including files from other conversations. The link opens the file currently at that path. Regular web links and app routes keep their usual behavior.
- The Agent opens attachments by stable file ID at `/files/libfile_…/<name>` or finds them through `message_search`. Renaming or editing a library file keeps existing messages linked to its current content. Temporary chat files stay private until the conversation is saved. Image count, model context and request size determine which images fit in one model call. Other images retain their paths and loading status. Vision-capable models can use `image_view` to open a path or reopen an `image://` reference. Animated images are represented by a still frame. The original file stays intact. Set `lifetime` to `turn` for the next model step, `loop` for the current Agent execution (the default), or `persistent` to load the image in later requests while its reference is in context. Image bytes are loaded for model requests and history holds the reference.
- New accounts receive separate default instructions for the personal Agent and the conversation Agent. Existing accounts keep their current instructions. In **Settings → Personalization → Custom instructions**, edit them under the personal Agent's name or **Conversation**. Select **Restore defaults** to replace the draft with that Agent's current template, then review it and select **Save**. Each workspace's `/AGENTS.md` points to the appropriate file. Saved changes take effect on the next model request. Clear and save an instruction file to disable its rules.
- The **Library** heading shows used storage and the account quota. Under **Filter → Sort by**, choose **Last modified** for the newest changes first or **Natural order** to put names like `File 2` before `File 10`. The browser remembers your category and sort order for each account.
- Choose **Folders** next to **All** to find your folders and shared folders at any depth. Inside a folder, **Folders** shows its immediate subfolders. Opening a result switches to **All** so you can see the files. Returning to the results restores **Folders**. Skills appear under **Skills**.
- Use **Create** in the library root or a folder to add a page, long-term memory, or skill. A page or memory occupies one Markdown file. A skill occupies a folder with `SKILL.md` and supporting files. Upload pictures like any other file.
- Type `$` to select a skill and `@` to reference a page. Search by title, directory, description, or tags. A selected page stays linked by file ID across moves and renames. To keep model context small, the Agent previews the first search page of up to 100 skills in each of `/mnt` and `/shared`. If more skills exist, the preview provides a search cursor for the rest. To use a skill, the Agent reads its `SKILL.md` and resolves supporting files relative to its folder.
- Use **Settings → Personalization → Memory** for private account-wide preferences and important facts at `/MEMORY.md`. The Agent loads this file on the first turn and checks for changes by content digest with each new batch of inputs. Store topical memories as Markdown files anywhere in the library. They inherit the same sharing permissions as neighboring files. After saving a temporary chat as an ordinary one, the Agent uses account memory starting with the next turn.
- Under **Settings → Storage → Chat file location**, choose an existing folder, create a folder, or select the library root. **Restore defaults** uses `/对话文件`. Clara creates the folder when needed and follows it if you move or rename it. Deleting the folder resets the setting.
- New chat uploads and attachments created for delivery by the Agent, including generated speech, use this location across ordinary and project chats. Existing files stay where they are. Work saved to an explicit path stays there too. Clara adds a numeric suffix when a name is taken or when `SKILL.md` would occupy a folder's skill manifest path.
- Attaching, forwarding, or branching a message shares the same file. File details list the conversations that reference it. When deleting a chat, you can move files created through chat to the trash once their final conversation reference is removed. The account remembers the last confirmed choice.
- Library files and folders can be moved to the trash in batches. Files continue to count toward storage until permanent deletion or expiration. The default retention is seven days and can be changed in **Administration → Runtime settings**.
- Run [`clara-code device`](../device-agent/README.md) on a computer and sign in if prompted. Keep the command running while using the computer from Cloud. Under **Settings → Connections → Local devices**, select the pencil beside a computer to rename it for your account. Both Agents and the device search use the new name. Existing references and `device://<id>/path` links still work. Disable the device to pause access, or press Ctrl+C in the terminal to disconnect. Both keep Cloud models available to Clara Code. Revoking the session ends device and model access for that login.
- When an administrator [enables SSH](configuration.md#runtime-settings), manage SSH keys and hosts under **Settings → Connections**. Generate an account key, install its public key for the login user on the host, and fill in the alias and port. Enter the host fingerprint manually or leave it empty to capture it on the first SSH handshake. Later connections verify the saved fingerprint. Both Agents can run commands at `ssh://<alias>/path` and read or write files at `sftp://<alias>/path`. Plan mode uses the same first-connection fingerprint handling. Search device files with `grep` and `glob`.
- If SSH is turned off during a chat, its remote working directory becomes unavailable. Ask the Agent to switch to `local:///mnt` or a connected desktop to continue there.
- An SSH connection can select another connection on the same account as a jump host to form a multi-hop path. Each hop must be enabled and use its own login user, account key, and trusted host fingerprint. Each intermediate host must allow SSH forwarding to the next hop. Disabling a hop pauses dependent paths.

### Creating and finding library files with the Agent

Create folders with `mkdir`, write complete files with `write`, and transfer them with `copy`. Clara recognizes OKF documents from their location and front matter. These examples show the start of each Markdown file, with the body following the closing delimiter.

| Destination | YAML front matter | Result |
| --- | --- | --- |
| `/mnt/Design/Checklist.md` | `---`<br>`type: page`<br>`title: Checklist`<br>`---` | Page |
| `/mnt/Design/Preferences.md` | `---`<br>`type: memory`<br>`title: Preferences`<br>`---` | Long-term memory |
| `/mnt/Design/Brief/SKILL.md` | `---`<br>`type: skill`<br>`title: Brief`<br>`---` | Skill with resources in `Brief/` |

The page and memory title follows the filename without `.md`. A skill title follows its folder name. A manifest with a title or name and no explicit type can also identify a skill. A `SKILL.md` directly in `/mnt` leaves the library root an ordinary folder. To change a title, rename its file or skill folder, or confirm the new title in the editor.

- `search({"type":"memory"})` lists accessible memories across folders. Add `"path":"local:///mnt/Design"` to narrow the scope or `"query":"colors"` to match a keyword. Continue with the returned `next_cursor` as `cursor` and keep the same path, type, and query. Use `stat` for metadata and `read` for the full document.
- `glob({"path":"local:///mnt/Design","pattern":"**/*.md"})` finds Markdown files by name. `grep({"path":"local:///mnt/Design","query":"teal","include":["**/*.md"]})` searches the text, including the body. The server walks stored files in batches of 256 by stable file ID and opens up to eight objects concurrently to overlap storage latency. Neither batch size limits the total matches. Follow the reported `offset` for more results and check warnings for skipped files.
- Run `go test ./internal/agentfs -run TestScanManyMarkdownFiles -v` to exercise traversal, pagination, and cancellation across 10,003 files. The fixture reuses a single object to measure traversal independently of upload and indexing.

### File transfers

Open a writable library folder, including one shared with you as an editor. Drop files onto the library, paste files with Ctrl+V or Command+V outside a text field, or choose **Create → Upload files**. The drop target shows the destination.

Open **File transfers** beside **Create** to see uploads from the current session and archive jobs together, newest first. Closing the panel keeps the list. **Clear** removes completed, failed and cancelled records without deleting library files. Uploads in progress, resumable uploads and jobs awaiting a conflict decision stay available.

Select a file, folder, or several entries and choose **Export archive**. Download the resulting `.zip` file from **File transfers** while it is cached. The archive preserves Markdown documents, empty directories and skill folders with their supporting files.

To unpack an uploaded `.zip` file, open its **More** menu and choose **Extract here**. You need write access to the folder containing the archive. The server keeps the original and creates a folder beside it, even when you start from search or favorites. Extracted entries inherit access from their destination. Clara recognizes pages, memories and skills from their contents, including a valid `SKILL.md` at the root.

For example, `notes.zip` extracts to `notes/`. If the archive contains a single top-level folder named `notes`, Clara uses it directly. If the name is taken, Clara tries `notes (2)/`, `notes (3)/` and so on, preserving existing files.

Processing continues when you close the browser. Reopen **File transfers** to review progress, cancel an active job or retry a failed one. Cancellation or failure before publication leaves the destination unchanged.

## Reminders

Open **Reminders** to create tasks, complete them, and search their titles and notes. The list includes tasks without deadlines. The calendar places dated tasks on their due day in the account time zone. A task can have a date, an exact deadline, or no deadline.

## Chat channels

To enable the deployment's shared Telegram bot, set `TELEGRAM_BOT_TOKEN` and the MTProto application credentials `TELEGRAM_API_ID` and `TELEGRAM_API_HASH` from [my.telegram.org](https://my.telegram.org). Restart after changing the configuration. Clara stores the Telegram session in the database using `SECRETS_CONFIG_KEY` and replaces cached authorization when the Telegram credentials change.

Open the personal Agent chat, select the details button in the upper-right corner, and choose a platform. A Telegram pairing code can be used once and expires after 30 minutes. Send the code by itself in a direct chat, or send `/pair@bot-username pairing-code` in a group. The web app refreshes the binding after the bot confirms it. Group members can invoke the personal Agent in the group and see its replies there. WeChat uses iLink QR pairing.

Telegram and WeChat support text, ordinary attachments, and images. WeChat also supports voice transcription input.

The Agent can send any readable image as a sticker. In a regular conversation use `file_send({"path":"local:///mnt/wave.gif","type":"sticker"})`. For the personal Agent, pass the same object in the `attachments` array of `message_send`. The original image remains unchanged. Web chat displays the picture as a sticker. Telegram prepares a native sticker from a compatible static JPEG, PNG, or WebP. If native conversion cannot preserve the image or animation, the adapter sends the original file. WeChat uses an image when possible. A confirmed external delivery reports the actual attachment formats in `delivered_types`.

Telegram also supports `file`, `image`, `voice`, `audio`, and `video`. Generated WAV files can be sent as voice messages. Choose `audio` for MP3 or AAC M4A and `video` for H.264 MP4 with AAC or no audio. WeChat supports `file` and `image` attachments.

The Agent receives the channel, chat type, and available sender identity with each new message. Message references in the Agent context use short IDs, including references to older messages.

## Sharing and document collaboration

Open **Share** on a folder, file, page, long-term memory, or skill. Choose viewer or editor access, recipient count and expiration. Send the link to recipients who can sign in and accept it. Accepted entries appear in **Shared with me**. Use **Manage access** to change a member's role or remove them. Link revocation affects future recipients.

Folder sharing includes existing and new descendants. The highest active role from direct and inherited grants applies. Moving a page out of a shared folder removes that inherited grant. Direct access follows the page ID. Copies receive new IDs and inherit access from their destination.

The library marks folders you share with a share icon and folders shared directly with you with a people icon. Grid cards show only the file or folder name below the preview. List view, chat search results and the file picker show the creator's current name. Older entries without a recorded creator show the owner's name. If a recorded creator's account no longer exists, the label shows an unknown account. File details always identify the owner.

Open a page, long-term memory, or skill manifest to collaborate. The editor shows other participants’ cursors, selections, and Agent activity. The server tracks active sessions in memory and saves edits to the file. If another edit changes the same content, the Agent needs to read the latest version before trying again.

The page chat uses the same conversation, history and queue as the full chat. A submission captures its page context when queued. The Agent can use the current page and explicit references with the normal project and sharing rules.

Use the chat position menu to minimize the panel. Drag the bubble to either lower corner or use the arrow keys while it has focus. Select it to restore the panel.

The [text file size limit](limits.md) applies to the full Markdown document, including its metadata header.

## Automations

Open **Automations**, create a rule, and enter the task for the personal Agent to perform when it receives the event. Cron rules use five fields, default to UTC, and can specify a time zone in the expression. Use **Run now** to execute a cron rule once, including paused rules. IMAP connects through TLS to public mail servers and uses an account username and application password. It starts collecting new mail after the first connection and resumes from the last processed position.

Select a cron rule to inspect its run history. Pending occurrences are waiting for delivery. Delivered occurrences may be waiting for the personal Agent to process them. Once linked to an execution, history displays its recorded state.

HTTP requests, IMAP emails and messages added manually to an enabled rule appear in its inbox. The personal Agent receives a `New inbox message.` notice with `channel=internal`, `event=inbox` and the full `inbox_message_id` in the header. It passes this ID to `inbox_read` as `message_id` to get the rule's task as configured at receipt, the source and the complete stored message. The tool returns the configured `task` separately from the external `message` data. IMAP reads the message in byte ranges, initially 1 MiB each, until the MIME parser has the complete body. It preserves the subject and sender and reports incomplete or unavailable body text.

The inbox marks a new message read on the first successful tool read. Deleting a message cancels any pending notification and prevents future reads. Messages received before this change keep their original delivery and read behavior.

Copy the HTTP inbox address and token from the rule details. Tokens are stored encrypted and can be displayed or copied from the details. Existing tokens keep accepting messages after an upgrade. Use **Reset token** to issue a new token that can be displayed, then update the sender. External systems can post valid JSON up to the configured inbox size, initially 512 KiB for the entire request body. Optional `subject`, `topic`, and `body` string fields supply the title, topic, and message text.

```sh
curl 'https://clara.example.com/api/automations/<rule-id>/inbox' \
  -H 'Authorization: Bearer <inbox-token>' \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: incident-123' \
  -d '{"topic":"payments","subject":"Service alert","body":"Check the payment queue"}'
```

A `202` confirms acceptance and returns the event `id`. Retry with the same `Idempotency-Key` and original body to obtain the original receipt, even after the message has been deleted. Using the same key with a different body or submitting a new message while the rule is paused returns `409`.

### Heartbeat

Open **Activity** in the personal Agent chat to see the heartbeat schedule and retained heartbeat history. Filter by running, needs attention, or completed, and hide scheduled heartbeats to focus on subscription activity. Use the Activity menu to switch to **Follows**. Administrators set the interval in [Runtime settings](configuration.md#runtime-settings) and the execution timeout and retention period in [Processing limits](limits.md). The initial timeout is 30 minutes per run. Completed records are kept for seven days by default. The personal Agent can request an earlier run. When heartbeats are disabled, new and edited follows wait until heartbeats resume.

Each heartbeat is one personal Agent run with its usual tools, including messaging and any configured web tools. The Agent chooses whether to review recent chats, feedback, or followed topics and whether to send a message. It uses the same account memory as in chat, keeping stable account-wide preferences in `/MEMORY.md` and topical notes in Markdown files under `/mnt`. Add followed topics or URLs under **关注** or ask the personal Agent to manage them. Saving a changed follow schedules a heartbeat, and its displayed check time reflects the Agent's report of an actual review.
