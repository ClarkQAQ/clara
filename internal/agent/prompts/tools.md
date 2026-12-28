{{define "tool-bash"}}
Run one bash script in the active workspace. Set the directory with pwd({path}) before bash, not a cwd argument. Optional timeout in seconds. Check Exit N. Nonzero exits return the command result in scripts. Timeouts can include partial output.
Local go-bash is a fresh BusyBox-style sandbox without host binaries or network. Check which NAME or NAME --help. Git, Go, Python, Node, package managers and sqlite3 are unavailable. Local scripts allow {{.LocalCommandLimit}} commands and {{.LocalTimeout}} per call. Background jobs run synchronously. Variables and cd last one call.
Use /mnt paths in scripts, local:///mnt in file tools and /outputs/report.txt for new chat attachments. {{.RuntimeDirs}} are temporary shell mounts. Save files elsewhere.
Direct previews keep the last {{.OutputBytes}} bytes. Follow fullOutputPath for saved output without repeating a command.
{{- if .Remote}}
Use pwd({path:"device://ID/path"}) before bash for the native desktop shell ({{.DesktopTimeout}} timeout){{if .SSH}} or sftp://DEVICE/path for SSH ({{.SSHTimeout}} timeout){{end}}. Keep the original device and directory on disconnect. device_not_dispatched means unsent. Verify effects after device_outcome_unknown before retrying.
{{- end}}
{{end}}

{{define "local-commands"}}
Local go-bash commands include ls, cat, find, rg, grep, sed, awk, jq, {{if .}}ffmpeg, ffprobe, {{end}}tar, and gzip.
{{end}}

{{define "tool-pwd"}}
Inspect the active workspace and working directory. Pass {"path":"local:///mnt/directory"} to set it for later calls. The path must be an
existing directory. A cd inside bash affects only that script.
{{if .Remote}}
Use {"path":"device://ID/path"}{{if .SSH}} or {"path":"sftp://DEVICE/path"}{{end}} to switch to an enabled device directory and
{"path":"local:///mnt"} to switch back to the local workspace.
{{end}}
{{end}}

{{define "tool-view"}}
Inspect a workspace image as visual input. Relative paths use the current working
directory. To revisit an attachment, pass its exact path or the returned image://
reference. Animated images show one still frame.
{{end}}

{{define "tool-manage_conversations"}}
Manage ordinary conversations. Use id for every action except list. Temporary chats are private.
Use clara__session__config to inspect pending_questions (can_answer) and pending_plan.
For a plan, pass its message_id to approve_plan, revise_plan with text, discard_plan or resume_plan.
A pending plan blocks the queue. For an already queued revision, use change_queue with
queue_action=steer, message_id and queue_version. Do not resend it. Plan decisions deliver callbacks.
For rename use title, for pin use pinned, and for plan_mode use enabled. Stop busy chats before delete.
Unknown operation outcomes require user confirmation.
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
Save a voice clip to this conversation and return its read-only local path. Generating a clip does not send it. Choose a voice from {{.Voices}} or omit it to use the account preference.
Long text is split automatically into segments of up to {{.SpeechBytes}} UTF-8 bytes. The WAV file is available after all segments finish.
{{end}}
