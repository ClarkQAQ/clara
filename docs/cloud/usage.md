# Use Clara Cloud

Open **Clara** in the sidebar for an ongoing conversation, or choose **New chat** for a task with its own history. If personal chat is locked, ask your administrator to [enable it for your account](README.md#start-a-personal-chat). If the model picker is empty, [connect a model](README.md#connect-your-first-model).

| I want to… | Where to go |
| --- | --- |
| Talk to Clara and pick up where we left off | [Personal chat](#conversation-and-personal-agents) · [Memory](#instructions-and-memory) · [Check-ins](#heartbeat) |
| Review a proposal before making changes | [Plan mode](#plan-mode) · [Questions](#interactive-questions) |
| Analyze a file or dictate a question | [Search, speech and documents](#search-speech-and-documents) |
| Use project instructions, memories or a skill | [Files and memory](#files-memory-and-connected-devices) |
| Work on my computer, an SSH host or a container | [Devices](#connect-a-computer) · [Containers](containers.md#access-and-execution) |
| Upload a folder or work with teammates | [Transfers](#file-transfers) · [Sharing](#sharing-and-document-collaboration) |
| Reach Clara outside the browser | [Chat channels](#chat-channels) · [Automations](#automations) |
| Change the interface or sign-in settings | [Appearance](#appearance) · [Language](#language) · [Account](#account-and-sessions) |

## Conversation and personal agents

Your **personal agent** can follow a conversation across the web, [Telegram and WeChat](#chat-channels). Tell Clara about a demo you're nervous about, practice the opening together, then ask her to draft release notes from the changes you share. She can also follow topics, handle scheduled tasks and coordinate work in ordinary chats while you keep talking.

![Clara shares a Markdown file with release notes and chats about a bubble tea break](images/personal-chat.png)

Start an **ordinary chat** in a project to use its working folder. **New chat** leaves the project and keeps your draft and attachments. Drafts are separate for each account, chat, file and page in this browser. An unsaved temporary chat expires after the [idle period](configuration.md#runtime-settings), initially 24 hours. Both agents use your account's models, files and quotas. You can [customize their instructions](#instructions-and-memory) separately.

- Personal chat shows delivered messages, typing and pending messages. Execution steps and tool output stay hidden, including when you reopen the chat.
- Ordinary chats show a live status and timer by default. Select the summary to inspect the steps, or turn on **Settings → Personalization → Expand execution while running** to open the active group automatically. The latest call closes when it finishes. Each group collapses when the agent starts writing, receives a message or finishes the turn. Earlier groups stay collapsed when you reopen a chat.
- In ordinary and personal chats, open a message's **More** menu to see when it was sent.
- Select a step's title or preview to expand it. The preview stays visible, and you can keep several steps open together. A script shows its source, individual calls and return value. It counts as one step even when it calls multiple tools. Each direct command and each visible thinking block also count once. Failures inside a script appear beside its call count. The group total counts only failed top-level steps.
- Open a command to follow the latest ten lines. **Show all** reveals earlier lines. The output copy button includes all captured lines, even when the script returned only an exit code. An interrupted command can have incomplete output. Viewing it again never runs it.
- Select a subagent's name to open its conversation. If the names don't fit, the summary shows the first names that fit and the total number of distinct subagents in the group. Expand the row to see their activity and open any conversation.
- Copy a response to keep the original Markdown. Wide tables and code blocks scroll horizontally.
- Branch from an answer or question to continue in a separate chat. Inherited turns keep their files together as you load older messages. Links in those answers open the same library files, even after you branch again or delete the source chat. If Cloud cannot verify a link in an older branch, open the file from its attachment card.
- Use **+** or type `@` in a saved or new non-temporary chat to find another conversation by title or message. You can reference archived chats, other projects and the personal chat. The inserted title stays the same after a rename. Open it to visit the source. The agent can read the referenced history as needed.
- Rate a reply in a saved chat to send feedback. The first manual rating in an ordinary conversation records a [snapshot including tool activity](agents.md#feedback-records). Withdrawing the rating leaves that snapshot available to administrators.
- Customize the personal agent's name and avatar in its chat. Choose a preset or upload an image. The default avatar responds to clicks, keyboard input and typing. Reduced motion and the sidebar use static expressions. On a phone, open **…** next to a bubble to copy, quote, download, react, rate or use **Read aloud** when available.

For tool behavior, child model selection and what survives a restart, see [How Cloud agents work](agents.md).

### Prompt suggestions

Each time you open a chat, the empty composer shows a tip about a command, shortcut or feature available there. For example, `/context` shows what goes into the next turn and `/fork` branches an ordinary chat. Narrow composers use shorter tips. The tip stays the same until you leave and cannot be inserted or sent. The personal Agent shows tips and never requests predictions.

In ordinary and temporary chats, the empty composer shows *Predicting…* while Clara prepares a suggestion. You can start typing immediately. If the suggestion matches the beginning of your draft, the rest appears in gray after the cursor. Press **Tab** or tap the **Tab** button at the end of the suggestion to add it to your draft. Press **Esc** to dismiss a pending or visible suggestion. You can edit or undo the insertion before sending.

**Settings → Personalization → Composer → Prompt suggestions** controls predictions across your Cloud account. Predictions are on by default. After a successful user turn with a visible reply, Cloud can make one additional model request even if you leave the page. This uses your model allowance. Pending decisions and queued follow-ups take priority. The browser matches your draft locally. Disabling predictions clears saved suggestions and keeps the tips.

### While a reply is running

Press Enter or Send to steer the current work. Press Alt+Enter or choose **Queue draft** to send a follow-up. If you changed the default in composer settings, Alt reverses that preference. Shift+Enter adds a line. On a touch screen, Enter adds a line and Send submits.

Pending messages appear above the composer. Select a row to expand its text. **Steer** moves a queued follow-up into the current turn. A tool batch finishes before the agent receives new steering. Remaining follow-ups start the next turn in submission order.

Open a message's **…** menu and choose **Withdraw and edit** to return it to the front of your draft with its attachments and inline references. The same menu lets you change the default send mode. The trash button discards a pending message. Different reply targets or page contexts stay in separate drafts. **Stop reply** returns your pending messages together in submission order, once on one device. Press Escape in an empty composer to stop. An open menu or input method takes Escape first. A failure, a manual pause or an agent stopping delegated work leaves the queue paused for review.

### Chat notifications

The notification panel groups new decisions, failed runs and explicit Web messages from the personal agent. Select a notification to open the conversation. Dismissing a notification leaves the question, plan or confirmation open in that chat.

When a continued turn stops again, review its latest execution. The WebUI sends the execution sequence with each confirmation so a stale tab cannot acknowledge a later interruption. Legacy clients that omit the sequence confirm the current interruption.

## Plan mode

Select **Plan** beside the add button to investigate before editing. New chats start in this mode by default. During planning, the agent can inspect files, run investigative commands on connected computers or SSH hosts and delegate research. Dedicated editing and publication tools are blocked.

1. Review the proposal. If the agent wrote a plain-text plan in its latest reply, use **More → Convert to plan** to turn that entire reply into a proposal without another model request.
2. Request revisions or approve it. Approval starts implementation and verification, even when you keep Plan mode on for future messages. By default, approval switches the composer out of Plan mode.
3. Stopping a run or switching off Plan manually pauses the plan. Choose **Continue plan** in either mode to resume. With Plan off and no pending proposal, any direct message, even a question or attachment, resumes a paused or blocked checklist. Discard the plan to start an unrelated task.
4. With Plan on, a new message starts another planning round. Approval replaces the previous plan. Discard the proposal to return to the earlier one.

During execution, each change to the checklist appears once in the conversation. Select an earlier revision to expand its steps.

The plan timer adds up execution and verification across runs. It excludes time in the queue, pauses and scheduled sleeps. Each checkpoint saves the total. Continuing a plan resumes that count, and the completion message shows the saved total in parentheses.

Change the startup and approval preferences independently in **Settings → Personalization → Composer**.

## Runtime modes

In an ordinary chat, open the model picker. **Swarm** and **Persistent** follow the ordinary reasoning levels on the same slider. Select the rightmost tick for Swarm or **∞** for Persistent. With the slider focused, use the arrow keys to change levels or press End for the last visible level.

Each selection applies to planning and execution. Swarm and Persistent use the highest advertised reasoning level for the main agent only. The main agent [chooses each child's reasoning level](agents.md#choosing-a-model-for-a-child) to suit its task. If a model advertises no levels, Clara leaves reasoning to the provider. The context panel shows the selected level and the main agent's actual effort.

| Level | What happens during a task |
| --- | --- |
| Swarm | Clara launches independent assignments in parallel as soon as it can, continues its own work and verifies the combined result. It handles trivial requests directly. In Plan mode, agents investigate only. |
| Persistent | Clara uses the same parallel workflow and adds an independent verifier during execution. It can return gaps to the workers, wait and resume work. |

Return to an ordinary level by moving the slider back. Hide either mode under **Settings → Personalization → Composer**. Hiding the selected mode restores the previous ordinary level or model default for future messages. Running and queued work keeps its selection. A message records changes since the last send as separate model and reasoning dividers. These timeline entries consume no model context.

Work continues after a browser disconnect. Timed waits and verification progress are checkpointed. Plan approval still applies. Expand a turn and select a child agent or activity to see its assignment, messages, calls and result in a read-only view. File changes cover recorded successful `write` and `edit` calls. Older runs only show the activity captured at the time.

## Interactive questions

Question cards appear above the composer. Selecting an option advances to the next unanswered question. For a custom answer, type your response and press Enter or select **Next**. Use the arrows to review or change answers. Once you have answered or skipped every question, select **Send** to submit your answers. Skipping every question closes the card without sending a message. Closing a card keeps the draft while the chat stays open.

A blocking question pauses work until answered. Other questions let independent work continue. Reopen a dismissed card from the button below the question while work is running, or expand the completed turn and select the question text later. The timeline quotes answered questions in order. [Processing limits](limits.md) start at 512 KiB per message or draft and 32 KiB per answer in UTF-8. The number of questions and choices is unrestricted.

Use the toolbar under a blocking question to copy the group and its options or read them aloud when speech is available. **Quote reply** leaves the answer card unchanged. **Branch in new chat** includes the questions and stops before the answers. The new chat has no pending answer card. **Regenerate response** is available only when the turn can still be retried.

## Interactive replies

In a new chat, try *“Our last five builds took 10, 10, 7, 7 and 6 minutes. We added caching on Wednesday. Can you chart the change?”*

![Clara comparing five build durations in an interactive chart](images/demo.png)

Ask for a chart, form or runnable example in an ordinary, temporary or project chat. Native components (`clara-ui`) can add text to your draft. Review it before sending.

- An interactive HTML page (`clara-html`) opens when generation finishes. For a plain `html` code block, choose **Run**. Expanding it opens a side pane or fills a narrow screen.
- **Code** and **Preview** preserve the running page. **Run again** resets it. Copy the source or download the HTML.
- Resize the pane by dragging the divider or using arrow keys with the divider focused. Double-click or press Enter to restore the 45% chat and 55% preview split. The browser remembers your choice.
- Agent-sent HTML attachments also preview in personal web chat. A link expands the preview. The filename opens the library. Your uploads remain file cards until opened.
- In the library, choose **Edit source** and save to refresh the preview. **Save as** creates a copy if the original changed or you only have read access.

## Files, memory, and connected devices

Create a project from the sidebar and select a working folder in **Library → Files**. For example, choosing `Design` starts the agent in `local:///mnt/Design` with instructions at `/mnt/Design/AGENTS.md`. Other files you own remain accessible under `/mnt`. Accepted shares appear at `/shared/<entry-id>` with the permissions their owner granted.

Ask the agent to use `read` for UTF-8 text and `view` for images. It can combine text and multiple images in [Code Mode](../../pkg/codemode/README.md#compare-images) and use `edit` to replace unique text in one file. Repeated blocks need enough surrounding text to identify the target. `write` creates or fully overwrites a file.

### Attach and find files

Use **Add → Add from Library** to search for files, pages or skills. Project chats start in their working folder. **Select multiple** can combine entries from different folders. Retry failed uploads individually or remove them before sending. Files retain their original format.

| Action | What to expect |
| --- | --- |
| Type `@` for a page or `$` for a skill | Search by title, directory, description or tags. Pages stay linked by ID. A skill loads its `SKILL.md` and resolves resources relative to its folder. |
| Open a file link in a reply | A path such as `/Design/report.pdf` opens the current file at that library path, even from another chat. Supported types preview, others download. Choosing a media filename pauses chat playback. |
| Forward a message or create a branch | Both point to the same file ID. Renames and edits follow the file. File details list referring chats. Temporary uploads stay private until you save the chat. |
| Browse the library | **Folders** finds owned and shared folders at any depth, or immediate children inside a folder. Opening one switches to **All**. Going back restores the filter. **Skills** lists skill folders. |
| Sort files | **Filter → Sort by** offers newest changes first or natural ordering such as File 2 before File 10. The browser remembers category and sort per account. |

The agent can retrieve attachments with `clara__context__list` or `/files/libfile_…/<name>`. Model context, image count and request size determine which images fit. Others keep their paths and load status. On a vision model, call `view` directly with a path or `image://` reference. In Code Mode, use `image(await tools.view({path, lifetime:"turn"}))`. Alternate `text()` and `image()` to [label each picture](../../pkg/codemode/README.md#compare-images) in order. Cloud keeps the references in the tool result and sends interleaved text and pictures together after the batch of tool replies. Set `lifetime` to `turn` for the next step, `loop` for the current execution (default) or `persistent` while the reference remains in context. Both forms of `view` keep the same reference in history and recheck access and revision on reuse. Animated images supply a still frame without changing the file. Inline tool pictures, selected references and input attachments share the model's image and request budgets. The model receives an explanation for omitted pictures.

### Instructions and memory

Clara can save a lasting preference or a confirmed decision as you work together. You can also ask her to remember, correct or forget something. Try *“I always order milk tea with 30% sugar and no ice.”* A one-off order can stay in chat history.

| What Clara remembers | Example | How it comes back |
| --- | --- | --- |
| **Important memories** | Your usual order, preferred name or how you like feedback | Cloud supplies the private account file `/MEMORY.md` at the start of a saved chat and checks for changes with each batch of input. |
| **Long-term memory** | Why the player skips the first 15 seconds, or what the team decided at rehearsal | Clara can search for a relevant Markdown note in the library and read it when the topic comes up. These notes inherit folder permissions. |

Under **Settings → Personalization → Memory**, choose **Manage** beside **Important memories**. Edit or remove the relevant lines and save. In **Library**, open a topical note to edit it, move it to the trash to remove it, or choose **Create → Long-term memory** to add one. Saving a temporary chat lets Clara use account memory on the next turn.

For explicit rules, open **Settings → Personalization → Custom instructions** and choose **Conversation** or the personal agent's name. Each workspace exposes its own rules at `/AGENTS.md`. **Restore defaults** loads the current template into the draft. Save to apply on the next model call, or clear and save to disable those rules. New defaults leave existing files intact.

### Creating and finding library files with the agent

Cloud workspaces support file operations without a connected computer. Use `read`, `write` and `edit` for file contents. In Code Mode, use `clara__library__mkdir` to create a directory, `clara__library__copy` to duplicate files or directory trees, `clara__library__move` to rename or relocate them and `clara__library__remove` to move them to the trash. Clara recognizes OKF documents by location and front matter. Keep the complete YAML or TOML header within the first 32 KiB so search can index its type, name, title, description and tags. Add the body after the closing delimiter.

| Destination | YAML front matter | Result |
| --- | --- | --- |
| `/mnt/Design/Checklist.md` | `---`<br>`type: page`<br>`title: Checklist`<br>`---` | Page |
| `/mnt/Design/Preferences.md` | `---`<br>`type: memory`<br>`title: Preferences`<br>`---` | Long-term memory |
| `/mnt/Design/Brief/SKILL.md` | `---`<br>`type: skill`<br>`title: Brief`<br>`---` | Skill with resources in `Brief/` |

Rename the file (or the skill folder) to change the title, or confirm a title in the editor. A manifest with a title or name can identify a skill without an explicit type. The library root stays an ordinary folder even if it contains `SKILL.md`. A model request initially previews up to 100 skills each from `/mnt` and `/shared` and includes a cursor to retrieve more.

- `clara__library__list({"type":"memory"})` lists accessible memories across folders. Add `"path":"local:///mnt/Design"` to narrow the scope or `"query":"colors"` to match a keyword. Continue with the returned `next_cursor` as `cursor` and keep the same path, type, and query. Use `clara__library__stat` for metadata and `read` for the full document.
- `clara__library__list({"path":"local:///mnt/Design","pattern":"**/*.md"})` finds Markdown files by name. `clara__library__search({"path":"local:///mnt/Design","query":"teal","include":["**/*.md"]})` searches the text, including the body. The server walks stored files in batches of 256 by stable file ID and opens up to eight objects concurrently to overlap storage latency. Neither batch size limits the total matches. Follow the reported `offset` for more results and check warnings for skipped files.

### File transfers

1. Open a folder you can edit. Drop files, paste outside a text field with Ctrl+V or Command+V, or use **Create → Upload files**. The drop target shows the destination.
2. For a ZIP download, select one or more files or folders and choose **Export archive**. Download it from **File transfers** while cached. Empty folders, Markdown and skill resources are included.
3. For extraction, choose **More → Extract here** on an uploaded ZIP. You need write access beside the original, even from favorites or search. Clara keeps the archive, detects pages, memories and skills (including a root manifest), and applies destination permissions.
4. Open **File transfers** beside **Create** to check progress, retry or cancel. Archive jobs continue after browser close. Failure or cancellation before publication leaves the destination unchanged. **Clear** removes finished records, keeping files, resumable work and conflicts awaiting decisions.

For example, `notes.zip` creates `notes/`. A single inner folder named `notes` goes there directly. When a name is taken, the new folder becomes `notes (2)/`, then `notes (3)/`, and so on.

### Storage and deletion

**Settings → Storage → Chat file location** sets the destination for new chat uploads and agent deliveries, including generated speech in ordinary and project chats. Choose the root, an existing folder or a new folder. Restoring defaults uses `/对话文件`. Clara creates the folder on demand, tracks moves and renames, and resets the preference on deletion. Existing files and explicit output paths stay in place. Name collisions and conflicts with a `SKILL.md` manifest get numeric suffixes.

The library heading shows usage and quota. When deleting a conversation, you can trash chat files that lose their last reference. Clara remembers the last confirmed choice. You can also trash files and folders in batches. They count toward storage until purged or expired, initially after seven days. Administrators can change this under **System → Runtime settings**.

### Connect a computer

Start the [device connector](../device-agent/README.md) on the computer. Double-click `clara-code.exe` in Windows File Explorer or run `clara-code device` and leave that terminal open.

In **Settings → Devices → Local devices**, use the pencil to rename the computer. Names change for both agents and device search. Existing `device://<id>/path` links still work. Disable the device to pause access. To disconnect, quit from the tray or press Ctrl+C in the connector terminal. Pausing and disconnecting preserve model access. Signing out ends both kinds of access.

When [SSH is enabled](configuration.md#runtime-settings), go to **Settings → Devices → SSH keys** to generate a key. Install the public key for the host's login user, add the alias and port, and enter the host fingerprint or capture it on first connection. Later handshakes check it, including in Plan mode. Use `sftp://<alias>/path` for files. Both `ssh://<alias>/path` and `sftp://<alias>/path` refer to the same host.

Find available hosts with `clara__source__list` and pass a directory URI as `cwd` to `shell`. The command runs with the selected host’s programs and native paths. It leaves the conversation’s working directory unchanged. Cloud never executes them in its local storage or on the server. For example, on a connected Linux computer with a work folder, the agent can run this Code Mode script.

```js
await tools.clara__transfer__copy({from: "local:///mnt/report.txt", to: "device://ID/work/report.txt"})
return await tools.shell({cwd: "device://ID/work", command: "wc -l report.txt"})
```

Replace `ID` with the connected computer’s ID. The source and destination can use different workspace URLs. Give the full destination path. An existing destination requires `overwrite: true`, which replaces an entire directory including entries missing from the source. Cross-host moves publish the copy first. For a Cloud source, Clara reads a fixed revision and checks the full tree again in the removal transaction. A concurrent change leaves the source in place.

For a device or SFTP source, `clara__transfer__move` automatically removes verified originals and temporary paths on success. If the source changes or a transfer is interrupted, check the destination and any [reported recovery paths](../device-agent/README.md#recover-a-moved-file) before retrying.

Use the [command limits](limits.md) for the selected host. Retrieve additional output through `read` with the saved reference and byte offset. If a device disconnects, check the outcome before repeating a command.

Run a search in the remote shell, for example `await tools.shell({cwd: "sftp://build/work", command: "find . -name '*.md'"})`. Only the command output travels back to Cloud. To search Cloud chat attachments, use `clara__library__search` with `"path":"/files"` or `read` with the exact attachment path.

For a jump host, select another connection on the same account. Each hop needs its own enabled login, key and trusted fingerprint. Intermediate hosts must allow forwarding. Disabling a hop pauses dependent paths. When SSH is disabled, use `local:///mnt` for library files or specify another connected host.

In the chat picker's **Devices and containers** section, search by SSH alias (terminal icon) or online computer name (monitor icon). Adding a reference passes paths and keeps the working directory unchanged. Click the name to open connection settings. If a device goes offline before sending, reconnect it or remove the reference.

### Inspect one device

Hover over a device name in **Settings → Devices**, the account administration dialog, the personal agent profile, the message composer, a sent message, a terminal path or the managed terminal list. You can also focus the control with the keyboard. In sent messages and SSH lists, tap the device icon to view status or the name to open settings. Tap a local computer's name in Devices to view its status. Press Escape or tap outside to dismiss the card. Typing in the composer also dismisses the preview.

Cloud checks enabled, connected computers and enabled SSH hosts in the background, even with the browser closed. Each device is checked again 60 seconds after its previous check finishes. Computers use the existing [device connector](../device-agent/README.md#inspect-device-status). SSH checks use the saved login and can record a host fingerprint on first use. Neither requires a separate monitoring agent.

After a 340 ms hover, the card reads the latest saved check and current chat activity. It refreshes from Cloud every five seconds while visible. Opening several cards in different tabs does not start additional device commands. Closing the card or hiding the page stops browser updates.

Expand **Active chats** to see which running turns used the device, their known working directories and links to the chats. Child tasks count toward their parent chat. A chat can use more than one directory. Locked and temporary chats hide paths. Administrators viewing another account see counts only. Managed terminal windows have a separate count.

The card shows CPU and memory usage, disk usage on the login user's home volume and the one-minute load average on supported systems. Offline or paused devices retain their last complete specifications and sample time. Unavailable readings disappear, and results expire after two minutes without a new check. The SSH list shows the automatic connection status. **Test SFTP connection** checks file access separately.

### Manage terminal windows

Choose **Terminal** in the chat menu to open the panel below the composer. Select a connected computer or enabled SSH host for a new window. Each window stays on its original host when the agent changes directory. Hiding the panel leaves the shells running. Older local windows retain their saved output and can be closed, but cannot accept input or restart.

Windows start with a numbered name such as **Terminal 1** in the interface language. Select a window and choose **More → Rename**, or double-click its name in the desktop list. Clear the name and save to restore the numbered label.

Open **Settings → Devices → Managed terminals** to find a [shared terminal window](../code/terminals.md) by its host and chat. Choose **Close** to stop the shell and its running program. Unlock a locked chat first. Under **Accounts → Manage connections**, administrators can stop a window by its number and ID suffix.

If a host disconnects, existing output remains visible and input pauses. Canceling a close or hiding the panel keeps the window. Confirming a close removes just that window from the chat, even after a restart. Programs can continue running on the host until shutdown succeeds. Archiving, deleting or discarding the chat removes its terminal history and requests shutdown of all its windows.

Under **Managed terminals**, **Pending close** means Cloud will retry automatically when the original device is reachable. Choose **Retry** to try immediately. A changed SSH login or an older window with no verifiable host identity can remain pending. **Remove record** stops future retries. A request already sent may still take effect, and a remote program may keep running.

## Sharing and document collaboration

1. Choose **Share** on a folder or file, including pages, memories and skills. Choose viewer or editor access, recipient count and expiration. Send the link. Recipients sign in, accept and find the entry under **Shared with me**.
2. To revoke existing access, use **Manage access**. Revoking a link affects future acceptances. The highest active direct or inherited role wins. Folder grants cover existing and future children. Items moved out lose that inheritance but keep direct grants. Copies get new IDs and inherit from their destination.
3. Open the same document to see cursors, selections and agent activity. [Live editing](collaboration.md) keeps sessions in memory and saves edits to the file. On a conflict, the agent must reread before editing. The [text limit](limits.md) includes the metadata header.
4. Ask a question in the page panel. It shares the full chat's history and queue and captures page context when queued. Minimize it from the position menu. Drag the bubble or use arrow keys to move it to either lower corner, then select it to return.

A share icon marks folders you shared. A people icon marks those directly shared with you. Grid cards display names. The list, chat search and picker identify the current creator, falling back to the owner for older entries or an unknown account for deleted creators. File details always show the owner.

## Search, speech, and documents

Available tools depend on the [channels and tier](configuration.md#tool-channels) assigned to your account. See **Settings → Usage → Analysis** for status and charged quantities.

### Search the web or use an MCP service

Ask Clara to look something up with `clara__web__search`. When page fetching is enabled, `clara__web__fetch` can read an individual URL. For [MCP](configuration.md#mcp-services), use `return await api()` in Code Mode to find the available server namespaces and `return await api(namespace)` to inspect the tools. Each service also has `list_resources`, `read_resource`, `list_prompts` and `get_prompt` under its own namespace. When a native tool has the same name the helper gains a `clara_` prefix. Use `read` for long results.

Each agent connects on demand and reuses its session within the run. Plan mode and read-only research use tools the provider marks read-only. The timeline names the service and original tool. Check interrupted calls before retrying. Cloud does not repeat a remote action to retrieve missing output.

### Dictate or listen

Click the microphone or press **Ctrl+Shift+D**. Allow browser microphone access on HTTPS or localhost. Use the square button or **Esc** to insert text at the cursor or replace a selection. The arrow transcribes and sends the combined draft. Empty results leave it unsent and unchanged.

Streaming audio.cpp shows revisable text separately while you speak. Other channels and offline models upload WAV segments in order after recording. Cancel to keep your original draft. On a later segment failure, completed text stays unsent in the draft. Completed requests are billed even if dismissed.

**Read aloud** and `clara__speech__generate` use the same channel and voices. Long replies play in order using segment sizes determined by the channel and speech settings. audio.cpp can play the first chunk immediately. A generated file appears once every segment succeeds. Replaying a cached recording reuses it.

### Read a recording or document

The Agent can use `clara__speech__recognize({path})` on a workspace file or attachment. Cloud splits 16-bit PCM WAV and Ogg Opus recordings to fit channel settings. For audio.cpp, Cloud converts the left channel to mono 16 kHz WAV. [DeepSeek speech recognition](https://api-docs.deepseek.com/zh-cn/guides/asr/) also uses the left channel and allows up to 8 MiB and 120 seconds per upload. Each successful upload is billed separately. Repeat reads of the same file version through the same channel in a run share the result with child tasks. If a segment fails, retrying the same file in that run reuses completed segments for the same channel revision and batch settings.

Ask the Agent to read an attachment or workspace file with `clara__document__ocr`. It accepts PDF, Word, PowerPoint, and image files. Use `text_recognition` for text or `rich_layout_recognition` for layout and coordinates. The first request processes the entire file. To continue, use `next_page` as `start_page` with the same file version and purpose during the same run. A page with `finish_reason` set to `length` has incomplete text. [DeepSeek OCR](https://api-docs.deepseek.com/zh-cn/guides/ocr/) accepts up to 100 MiB and 1,000 pages per file, with a 120-second upload deadline and a 180-second total deadline.

### Generate or edit an image

With an [image channel](configuration.md#image-generation) enabled, use `clara__image__generate({prompt})`. An optional `path` supplies an image to edit. The result is a PNG path. Link it in an ordinary chat with Markdown, or include it as an attachment in `clara__message__send` for a personal agent.

## Reminders

Create, complete and search tasks by title or notes in **Reminders**. Set a day, an exact deadline or neither. The list includes undated tasks. The calendar uses the account time zone.

## Chat channels

Open the personal chat's details in the upper-right corner and choose a platform.

- **Telegram** needs the deployment's shared bot. An administrator sets `TELEGRAM_BOT_TOKEN`, `TELEGRAM_API_ID` and `TELEGRAM_API_HASH` (MTProto credentials from [my.telegram.org](https://my.telegram.org)) and restarts Cloud. The database stores the session with `SECRETS_CONFIG_KEY`. Changing credentials replaces cached authorization. Send the single-use code in a direct chat within 30 minutes, or send `/pair@bot-username pairing-code` to a group. Group members can invoke the agent and see its replies. The browser updates after confirmation.
- **WeChat** uses an iLink pairing QR code. It accepts text, files, images and voice transcription input.

To change how long a file can stop moving, edit the transfer idle timeout under the linked chat and save. Clear it to use the system HTTP request timeout. Each binding can use a different value, including chats on the same Telegram bot. The setting also covers files attached to quoted messages. See [uploads and attachments](limits.md#uploads-and-attachments).

Both channels supply the conversation type and available sender information. The agent sees short message IDs. Telegram supports `file`, `image`, `voice` (including generated WAV), `audio` (MP3 or AAC M4A) and `video` (H.264 MP4 with AAC or silent).

Ordinary chats can display a linked file such as `[Wave](local:///mnt/wave.gif)`. For a sticker, pass `{"path":"local:///mnt/wave.gif","type":"sticker"}` in the personal agent's `clara__message__send` attachments. Web chat displays the original as a sticker. Telegram converts compatible static JPEG, PNG or WebP and sends the original when conversion would lose content. WeChat uses an image where possible.

### Resolve interrupted deliveries

A send with an unknown outcome pauses later sends on that channel. Check the actual conversation and all attachments. **Received all** records your confirmation for this batch and resumes the queue without resending it. You can confirm receipt while the channel is paused. Resending requires an enabled channel. This confirmation is separate from a channel acknowledgement. It preserves the last known attachment progress. Use **Resend unconfirmed parts** if a part is missing. The platform may already have received a part whose acknowledgement was lost. A later interruption has its own revision, so an old confirmation cannot resolve it.

## Automations

Create a rule in **Automations** and describe what the personal agent should do on receipt. Try a cron rule with `0 9 * * 1` to request a Monday summary at 09:00 UTC. Select the rule to review its runs.

| Trigger | How to use it |
| --- | --- |
| Cron | Use five fields, optionally with a time zone. The default is UTC. **Run now** also works on paused rules. Pending events await delivery. Delivered events may still await processing. Linked runs show their execution state. |
| IMAP | Connect over TLS to a public mail server with a username and application password. Collection starts with new mail after first connection and resumes from the last position. |
| HTTP | Copy the rule's inbox URL and token. Send JSON as shown below. Use **Reset token** to replace a token and update the sender. Existing tokens continue to work across upgrades. |
| Manual | Add a message to an enabled rule's inbox to test the task. |

### Send an HTTP event

Replace the sample URL and token. The initial inbox size is 512 KiB for the entire JSON body. Optional string fields `subject`, `topic` and `body` set the title, topic and text.

```sh
curl 'https://clara.example.com/api/automations/<rule-id>/inbox' \
  -H 'Authorization: Bearer <inbox-token>' \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: incident-123' \
  -d '{"topic":"payments","subject":"Service alert","body":"Check the payment queue"}'
```

A `202` response returns the event `id`. Retry with the same body and `Idempotency-Key` to obtain the original receipt, even after deletion. A changed body with that key or a new message to a paused rule returns `409`.

HTTP, IMAP and manual messages notify the personal agent via `channel=internal` and `event=inbox`. It passes the full `inbox_message_id` to `clara__inbox__read` as `message_id`. The result separates the rule's task at receipt from external content. IMAP uses byte ranges (initially 1 MiB) to parse the complete MIME body, keeps sender and subject and reports unavailable or incomplete text. The first successful read marks the message read. Deletion cancels pending notifications and further reads. Earlier records keep their original delivery and read behavior.

### Heartbeat

Clara can start a conversation even when you haven't set a reminder. For example, after you tell her about an upcoming demo, she might ask how it went. A heartbeat gives her a chance to check in. She may stay quiet. If you want a message at a particular time, set up a [cron rule](#automations).

Open **Activity** in the personal chat. Filter running, needs-attention or completed runs, or hide scheduled checks. Switch to **Follows** to add topics and URLs. You can also ask the agent to manage them. An edit schedules a check. If checks are disabled it waits until they resume. A topic's check time reflects an actual review reported by the agent.

Each heartbeat is a personal run using the same memory, notes and available tools as chat. It can check recent conversations, feedback or follows, send a message, stay silent or request an earlier run. Administrators control [frequency](configuration.md#runtime-settings) and [execution and retention](limits.md). A run initially has 30 minutes and completed records stay available for seven days.

A heartbeat yields to a new Web or linked-channel message before another model call or tool batch while its work is still safe to defer. Paused queues and messages deliberately queued for later keep their ordering. A heartbeat that has already sent a message or started a write finishes handling its result. Follow changes survive a yield, interruption or failed check. The scheduler scans eligible accounts in pages of 64 and starts up to 64 heartbeats per poll, subject to worker availability. Both values use the existing dispatch batch size. A busy page does not block later accounts.

A heartbeat can request an extra early check for new personal chat input with `clara__tick__report`, `next_after_seconds` and `only_if_new_messages`. When no new input arrived and there are no follows, the extra check records `no_new_messages` without calling a model. Only successful runs advance the stored message sequence, up to the sequence seen at the start. The regular check, explicit schedules and external follow checks keep their triggers.

## Appearance

Under **Settings → Appearance**, choose **Copy theme** to copy one line beginning with `clara-theme-v1:` followed by the Clara appearance JSON. If clipboard access fails, copy the selected text manually. Choose **Import theme**, paste the text and confirm. You can also paste the entire contents of an older Clara JSON file with `version` set to `1` and an `appearance` object. Cancel or press Escape to leave the theme unchanged. Import preserves your own execution detail expansion setting.

Changes appear immediately on this device. The WebUI saves 350 milliseconds after the last edit so successive changes can be sent together. Other signed-in devices receive the saved values, including edits made by an Agent. Concurrent edits merge by field within the shared, light and dark profiles. If two edits disagree on one field, the saved server value wins for that field and the WebUI identifies it. Other pending changes are kept.

The system theme choice syncs across devices. Each device uses its own light or dark mode. The open conversation, sidebar visibility, scroll position and draft stay local.

## Language

Select **English** or **简体中文** at sign-in. Without a choice, Clara checks browser languages in order, including regional variants, then falls back to Simplified Chinese. The browser remembers your selection. On first sign-in without an account preference, that selection becomes the [account language](api.md#account-language-and-home-greetings).

Change it under **Settings → General → Language**. The current interface updates immediately. Other connected sessions receive the saved language immediately. Use **Retry** if saving fails. The preference also covers change-of-email messages, pairing confirmations, payment titles and built-in greetings. Editing or reordering `/GREETINGS.txt` makes the whole list custom. Restore the original list to resume translation. Saved content and instructions keep their original language. Both initial instruction files are in English.

## Account and sessions

- **Settings → Account** sets the name used by teammates and both agents. Leave it empty to follow the preview, or type that name to keep it after an email change. The fallback uses the email before its last `@`, the first eight hexadecimal characters of the Nostr public key or the last eight characters of the account ID, in that order. Identity checks also show a full identifier.
- **Settings → Security** lets you set up an authenticator, save single-use recovery codes, and copy the model API base URL or copy and rotate your key. History follows account time and deployment audit retention.
- **Active sessions** lists this session first and others by sign-in time. Manage trust or sign out individually. Signing out everywhere includes this device. Browser, desktop and delegated sessions stay active until signed out, replaced or revoked. Single-use sign-in links expire after five minutes.
