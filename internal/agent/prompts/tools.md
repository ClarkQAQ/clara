{{define "tool-shell"}}
Run one command in the selected host's native shell. Cloud local workspaces support file tools only. Select a listed host by passing cwd:"device://ID/path" for a desktop or container://ID/path for a Linux container ({{.DesktopTimeout}} timeout){{if .SSH}} or sftp://DEVICE/path for SSH ({{.SSHTimeout}} timeout){{end}}. Use the host's path syntax in commands. Optional timeout in seconds. Check Exit N. Nonzero exits return the command result in scripts. Timeouts can include partial output.
Direct previews keep the last {{.OutputBytes}} bytes. Follow fullOutputPath for saved output without repeating a command.
Keep the original device and directory on disconnect. device_not_dispatched means unsent. Verify effects after device_outcome_unknown before retrying.
{{end}}

{{define "tool-view"}}
Inspect a workspace image as visual input. Relative paths use the current working
directory. To revisit an attachment, pass its exact path or the returned image://
reference. Animated images show one still frame.
{{end}}

{{define "tool-clara__context__list"}}
Read original visible messages, never reasoning or tool traffic. Use owner_id to read a specific
conversation, including a conversation referenced by the user. Without owner_id the default
scope=current reads this conversation. Use scope=all to search all accessible conversations.
Temporary conversations can only read their own messages. Use query for message keywords and
channel to filter by channel. Omit query to read recent messages. Use a message reference such
as "#42" for message_id and keep its owner_id when following a result from another conversation.
Use offset to retrieve complete long text. For channel quotes, continue with the same
message_id and quote_offset set to next_quote_offset until it is absent.
Use around_seq for neighbours. Combine exclusive after_seq and before_seq bounds for a range.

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

{{define "tool-clara__speech__recognize"}}
Transcribe a workspace file or attachment. Accepts 16-bit PCM WAV or Ogg Opus up to
{{.ASRBytes}} bytes and {{.ASRSeconds}} seconds per Cloud batch. Longer recordings are split automatically. DeepSeek receives at most 8 MiB and 120 seconds per upload. Cloud sends audio.cpp mono 16 kHz WAV. Stereo recognition uses the left channel. Returns text and duration_ms.
Each successful recognition is billed by audio duration, rounded up to seconds.
{{end}}

{{define "tool-clara__speech__generate"}}
Save a voice clip to this conversation and return its read-only local path. Generating a clip does not send it. Choose a voice from {{.Voices}} or omit it to use the account preference.
Long text is split automatically into segments of up to {{.SpeechBytes}} UTF-8 bytes. The WAV file is available after all segments finish.
{{end}}
