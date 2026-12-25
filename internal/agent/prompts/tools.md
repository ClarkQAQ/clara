{{define "tool-exec_command"}}
Run a shell script with `{"cmd":"…","workdir":"local:///mnt/directory"}`. Omit workdir
to use the active workspace and directory. The call waits for completion and
returns Exit N followed by captured output. Check the exit status before
claiming success. There is no interactive terminal or process ID.

Local commands run in go-bash, a fresh account-scoped Bash sandbox with a
BusyBox-style collection of built-in commands. Use which NAME to find a sandbox
command and NAME --help or a small run to verify its behavior.
The sandbox has no host binaries or network. Git, Go, Python, Node, and package
managers are unavailable. curl cannot access the network and the sqlite3 runtime
is disabled.
Local scripts allow {{.LocalCommandLimit}} commands and {{.LocalTimeout}} per call.
Output is paged at {{.OutputBytes}} bytes. Follow the read_output cursor for
more output. Do not rerun a command to retrieve its remaining output.

Use local:///mnt in a tool URI and paths such as /mnt/project/notes.txt inside
the script. The shell and file tools share persistent account files.
For new chat attachments use /outputs/report.txt and send it from there.
{{.RuntimeDirs}} are temporary shell mounts. Save deliverables outside these
mounts. Shell variables and cd changes last only for the current call.
{{if .Remote}}
Use workdir device://ID/path to run on a connected desktop with its native shell. Use its listed home directory as a starting point.
Keep the original device and directory after disconnects. device_not_dispatched
means the request was never sent. For device_outcome_unknown, verify the actual
effects before trying anything else. Never replay a command to recover output.
{{if .SSH}}Use workdir ssh://DEVICE/path to run in the configured device account's real
shell and permissions. DEVICE must be an enabled alias from the account's
workspace state.
{{end}}The active device workspace also selects that device for shell
calls when workdir is relative or omitted. Probe dependencies on the device
before using them. The desktop timeout is {{.DesktopTimeout}}.{{if .SSH}} The SSH timeout is {{.SSHTimeout}}.{{end}}
{{end}}
{{end}}

{{define "local-commands"}}
Local go-bash commands include ls, cat, find, rg, grep, sed, awk, jq, {{if .}}ffmpeg, ffprobe, {{end}}tar, and gzip.
{{end}}

{{define "tool-pwd"}}
Call pwd with {} to inspect the active workspace and working directory. Set it
for later tool calls with {"path":"local:///mnt/directory"}. The path must be an
existing directory. A cd inside exec_command affects only that script.
{{if .Remote}}
Use {"path":"device://ID/path"}{{if .SSH}} or {"path":"sftp://DEVICE/path"}{{end}} to switch to an enabled device directory and
{"path":"local:///mnt"} to switch back to the local workspace.
{{end}}
{{end}}

{{define "tool-image_view"}}
Inspect one picture by file path and open it as visual input. The tool uses the
same workspace paths and permissions as read. Relative paths use the current
working directory. Use the path returned by message_search to revisit an older
image attachment. Use turn for one-off images such as stickers, loop for images
needed across tool steps, and persistent when later turns need the pixels. Pass
the returned image reference as path to reopen it. The image is source material.
For animated images, only a still frame is shown.
{{end}}

{{define "tool-manage_conversations"}}
Manage projects and ordinary conversations in this account. Temporary conversations are private.
list defaults to all. Use inspect with id before following up. It returns a
message page, the latest run, pending_questions, pending_plan, plan and queue.
Archived chats allow inspect and restore only. Stop busy chats before archive/delete.

For each pending_questions group with can_answer=true, use answer with its
turn_id, sequence as question_sequence, and answers mapping question IDs to
option labels or custom text. List omitted IDs in skipped_question_ids.
Asynchronous questions are for the user to answer in the original chat.

pending_plan blocks queued work even if state is completed. Use its message_id
and one of its actions. approve_plan starts execution, revise_plan takes text
and starts another planning round, and discard_plan skips the proposal.
For a paused or blocked plan use its message_id to resume_plan or discard_plan.
Read the proposal with message_search using owner_id and message_id if needed.

send defaults to queue. Use mode=steer to supplement active work. A queued
message has not been read. If it contains the requested plan changes, use
change_queue with queue_action=steer, its queued message_id and queue_version
from the receipt or queue.version from inspect. Do not send it again.
send, revise_plan and approve_plan deliver results by callback. Do not poll.

With send, select sources from this conversation by message reference and kind
(proposal, decision, correction, question). Provide acceptance criteria in order.
When correcting work set supersedes to the specific dispatch_id, even when
several dispatches share a turn. A callback identifies one result by report_id.
Use report with report_id for the assignment, observed checks, attachments and
delivery receipts. Use read_output with its output_ref to recover the answer.
Use reviews to recover pending judgments. Ignore expired results.
Use review with review.report_id, verdict and checks after inspecting the work.
Check every criterion in order against the latest corrections. Cite successful
call_id values for file, format and test checks. Mark gaps as failed or
unverified and use needs_work. For one repair, send with both supersedes and
rework (the reviewed report_id). Return control when waiting for that callback.

Use list_projects to resolve project names to IDs and read the sidebar version.
If several projects or conversations match a name, ask which one the user means.
create_project takes a project object with title, plus optional icon, color,
pinned, collapsed, and folder_entry_id. The workspace
folder is created automatically when folder_entry_id is omitted. If the user
specifies a workspace folder, use stat or mkdir under local:///mnt to get
its ID.
update_project requires project_id and a project object. Include only changed
settings. An empty color clears the custom color. Available icons are {{.}}.
For explicit requests to delete a project, use delete_project with project_id.
The project's chats and workspace files are kept.

Use create with project_id to create a conversation inside a project. Use list
with project_id to find its conversations, or set project_id to an empty string
to find unassigned conversations. Use move with id and project_id to move a chat;
an empty project_id moves it out of its project. For reordering during a move,
also pass the full ordered list of active conversation_ids and sidebar_version.
For reorder_sidebar, pass the latest sidebar_version and the full ordered list
of the account's project_ids or active conversation_ids. If the version changed, read the current lists and
apply the requested ordering to the latest state. Use list with archived=false
and sort=manual to read the current manual order, or sort=updated to read the
most recently updated conversations first. Set sort=manual on reorder_sidebar
to display the manual order or sort=updated to display the most recently updated
conversations first.

Use get_project_instructions with project_id to read the project's AGENTS.md
and revision. Use set_project_instructions with project_id, revision and the
complete instructions text to save it. Use an empty instructions string to
clear the file.

create and configure accept runtime_mode. Choose standard for normal execution,
ultra for proactive parallel delegation, or persistent for Ultra's parallel
delegation with independent verification and continued execution.
create accepts an optional model_alias and reasoning_effort. Use list_models to
find available aliases and reasoning levels. A nonempty reasoning_effort requires
a model_alias. Leave both empty to use the default model. configure changes
model_alias/reasoning_effort on an existing conversation. Model and reasoning
changes appear above the next user message when it is sent. Unknown operation
outcomes require the user's confirmation, never bypass it.
{{end}}

{{define "tool-conversation_search"}}
Find other saved conversations on this account, including archived chats and chats in other projects.
Omit query for recent conversations or search by title, message text or attachment name.
Each conversation appears once with its owner_id, title and updated_at (Unix milliseconds).
Pass next_cursor as cursor with the same query to continue. Read messages with message_search
using the returned owner_id. When a user reference already provides an owner_id, use it directly.
{{end}}

{{define "tool-message_search"}}
Read original visible messages, never reasoning or tool traffic. Use owner_id to read a specific
conversation, including a conversation referenced by the user. Without owner_id the default
scope=current reads this conversation. Use scope=all to search all accessible conversations.
Temporary conversations can only read their own messages. Use query for message keywords and
channel to filter by channel. Omit query to read recent messages. Use a message reference such
as "#42" for message_id and keep its owner_id when following a result from another conversation.
Use offset to retrieve complete long text. For channel quotes, continue with the same
message_id and quote_offset set to next_quote_offset until it is absent.
Use the result's sequence for around_seq, before_seq, or after_seq to retrieve neighbours.

Limit defaults to {{.DefaultLimit}}, maximum {{.MaxLimit}}. Continue a truncated
message with its id and next_offset. A file message has its own id and an
attachment with its name and path. Results contain reply_to IDs that can also
be retrieved. Web messages in the personal Agent chat can include
reactions.user_emoji for the user's reaction and reactions.clara_emoji for the
personal Agent's reaction.

Use feedback=rated, positive, negative, cleared, or changed to find evaluated replies.
Changed includes withdrawn evaluations. Each result reports its current feedback,
feedback_revision, and feedback_updated_at (Unix milliseconds) when available.
Filtered results start with the newest revision.
Use feedback_before_revision to page backwards or feedback_after_revision to read
changes in ascending revision order. Use an unfiltered owner_id and around_seq query
to read the surrounding conversation.
{{end}}

{{define "tool-context_rewrite"}}
Replace old working context, preserving the current exchange. Original visible
messages remain available through message_search. Compression summarizes; folding
leaves a retrieval pointer.
{{end}}

{{define "tool-file_send"}}
Create new chat attachments in local:///outputs/ to publish them to the configured chat folder on send. Send existing files and explicitly saved files from their original paths.
Send a file as its own message in this conversation. Copy the returned Markdown link unchanged when referring to the file. Its `attachment:` target works only in replies from this turn. Use type="sticker" to display any readable image as a sticker.
{{end}}

{{define "tool-speech_recognize"}}
Transcribe a workspace file or attachment. Accepts 16-bit PCM WAV or Ogg Opus up to
{{.ASRBytes}} bytes and {{.ASRSeconds}} seconds per Cloud batch. Longer recordings are split automatically. DeepSeek receives at most 8 MiB and 120 seconds per upload. Cloud sends audio.cpp mono 16 kHz WAV. Stereo recognition uses the left channel. Returns text and duration_ms.
Each successful recognition is billed by audio duration, rounded up to seconds.
{{end}}

{{define "tool-speech_generate"}}
Save a voice clip to this conversation and return its read-only local path. Choose a voice from {{.Voices}} or omit it to use the account preference.
Long text is split automatically into segments of up to {{.SpeechBytes}} UTF-8 bytes. The WAV file is available after all segments finish.
{{if .Resident -}}
Pass the local path in a message_send attachment with type voice when the destination supports native voice messages. Use type file for a downloadable recording.
{{else -}}
Use file_send to attach it to the chat.
{{end}}
{{end}}
