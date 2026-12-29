# Configure processing limits

Use the narrowest setting that covers the operation you want to change. [Standalone Code sessions](../code/configuration.md) use their own settings.

| To change | Open in Administration |
| --- | --- |
| General file size, initially 128 MiB | **System → Runtime settings → Files and storage** |
| A specific file type, command deadline or archive budget | **System → Processing limits** (`/admin/limits`) |
| Requests to a particular provider instance | **Manage tools →** the channel's **Processing limits** |
| Context compaction for all built-in Agents | **System → Processing limits → Context compaction** |
| Image inputs or compaction for a managed model | **Manage models →** the model's **Processing limits** |

A blank field inherits the value shown as a placeholder. Enter a value to override it, even if it equals the parent today. Clear it to follow the parent again. Focus a setting name for its scope. Save each page separately. The two System pages share a revision. On conflict, reload the saved revision and reapply the change. Returning focus refreshes client settings. Running tools keep their original deadlines.

## Defaults and scope

Cloud counts file sizes and UTF-8 text in bytes. KiB and MiB use powers of two. Administrative durations are nanoseconds. Expiration timestamps use milliseconds, so heartbeat retention and idle expiry need at least 1 ms. Client durations are [reported separately](api.md#runtime-limits).

| Keys | Initial value | Scope |
| --- | --- | --- |
| `pdf_bytes`, `image_bytes`, `office_bytes`, `text_bytes`, `audio_bytes`, `video_bytes` | Inherit `storage.max_file_bytes` | Each file, including uploads, Agent sources and previews |
| `zip_bytes` | Unlimited | Compressed bytes per archive extraction, import or export |
| `tree_bytes` | Unlimited | Sum of uncompressed file bytes per archive |
| `tree_entries` | Unlimited | Files and directories per archive, including implicit parents and any added extraction folder |
| `message_bytes`, `answer_bytes` | 512 KiB, 32 KiB | Message body and draft individually, or one answer |
| `quote_chars`, `history_bytes` | 8,192 characters, 4 MiB | Quote summary and recent history supplied to the model |
| `search_bytes` | 8 KiB | Search query text |
| `reserve_tokens` | 16,384 tokens | Headroom for a model response. When the remaining window drops below this count, compaction blocks the next request. |
| `background_tokens` | 32,768 tokens | Start a background summary this many tokens ahead of the blocking threshold. Zero disables background work. |
| `keep_recent_tokens` | 20,000 tokens | Target amount of recent history to carry forward verbatim, preserving complete tool calls and results. |
| `tool_timeout`, `task_wait` | 10 min each | Ordinary tool deadline and one wait for a delegated task |
| `task_concurrency`, `parallel_tools` | 500, 5 | Concurrent child tasks per turn and parallel read-only tools |
| `output_bytes` | 512 KiB | Tool output page budget |
| `command_timeout` | 30 min | Common command execution deadline |
| `ssh_command_timeout`, `desktop_command_timeout` | Inherit `command_timeout` | Command execution on the selected host |
| `image_pixels` | 32,000,000 pixels | Source decoding for model inputs, thumbnails and BlurHash generation at ingestion |
| `mail_bytes`, `inbox_bytes` | 1 MiB, 512 KiB | Mail processing and HTTP inbox payload |
| `tick_timeout`, `tick_retention`, `temporary_ttl` | 30 min, 7 days, 24 hours | Heartbeat execution, retained activity and temporary chat inactivity |

### Context compaction

The three token settings use the selected model's context window. Each managed model inherits the system values independently, including explicit zeroes. Clear a model field to follow the deployment setting again. Clear a system field to restore the built-in value. Child tasks use their own model's settings.

For a 128,000-token window with the initial settings, the Agent can prepare a summary once the projected request exceeds 78,848 tokens. It can use the summary at the next safe boundary if the summarized prefix still matches. Above 111,616 tokens, the Agent checks for a usable summary and compacts before proceeding. Recent messages, pending input and intact tool exchanges can change the exact number of retained tokens. Compaction updates the model context and leaves the conversation record available.

A background summary can finish after the reply. Cloud saves it only if the conversation still has the matching checkpoint. At the next preparation, an interrupted summary can restart at its recorded boundary. See [retention and recovery](../code/prompts.md#window-budgets-and-compaction).

### Archive processing

Budget compressed traffic, uncompressed space and directory entries independently in **System → Processing limits → Archive processing**. Clear a value for unlimited processing in that dimension. Actual bytes and entries determine success. An overrun fails the job before publication. File-type and destination account quotas still apply.

ZIP64 supports large offsets and counts. Each entry's versioned user metadata occupies the central directory comment, whose length is a 16-bit field. The writer reports unencodable records. Local upload parts hold up to 8 MiB. S3 uses the larger of 8 MiB and the archive length divided by 10,000, rounded up, to stay within the S3 part count. Processing continues across all parts. See [archive jobs](api.md#archive-jobs).

## Channel and model limits

The account's assigned channel determines the provider limits. Two channels using the same provider can differ. Each child task uses the limits of its own model. Entries start with built-in defaults except for [context compaction](#context-compaction), which inherits system values.

| Editor | Keys | Initial value | Scope |
| --- | --- | --- | --- |
| Web search | `web_query_runes`, `web_results` | 1,024 characters, 50 results | Query and requested results per search. The character limit also applies to personal Agent watch keywords when a search channel is available. |
| Document recognition | `ocr_pages`, `ocr_timeout` | 5 pages, 10 min | Pages returned per batch and recognition deadline. The first request processes the entire document. |
| Speech synthesis | `speech_bytes` | 16,000 bytes | UTF-8 text per segment. The same section controls the request timeout and maximum audio size per synthesis request. |
| Speech recognition | `asr_bytes`, `asr_seconds` | 32 MiB, 600 seconds | Dictation and file transcription segment before provider constraints |
| Model | `input_images` | 32 images | Attachments, image views and rendered PDF pages share the image count per Agent request. |
| Model | `image_output_pixels`, `image_edge` | 4,000,000 pixels, 3,072 pixels | Image area and longest edge after resizing. The edge also bounds PDF render width. |

- **MCP** uses the system settings. Each connection test, complete manual catalog fetch and tool call uses `tool_timeout`. An established SSE session can span calls within a run. Page through results with `read_output` under `output_bytes` without repeating remote actions.
- **Recognition** uses whichever byte or duration budget is reached first. Live audio.cpp counts raw mono PCM16 at 16 kHz (32,000 bytes per second). File conversion includes a 44-byte WAV header. DeepSeek adds its own 8 MiB and 120-second constraints. Billing rounds each successful segment up to whole seconds, using the submitted sample count when duration is missing.
- **Synthesis** on audio.cpp counts decoded PCM before stereo mixing. Zero removes that channel size limit. An overrun stops playback or file generation. The complete WAV still has to fit the deployment audio limit. Telegram converts rates unsupported by Opus to 48 kHz for native voice.
- **Imports** restore the exported common file size. Existing channel and model overrides move to their owners on upgrade. Current backups keep overrides with their owners. [Convert older files](upgrades.md) before importing them.

## How work continues

### Uploads and attachments

The planner initially knows only the declared size and checks the largest eligible file size. Before publication Cloud checks the actual content against current limits, identifying OOXML from the archive directory. Unknown types inherit the common value. Renaming preserves the type. A lower limit leaves existing objects stored. Pages, memories and skill manifests count the complete file.

Retry direct confirmation while its session is valid. Unconfirmed staging objects expire after the signed upload and confirmation window. No attachment count applies to pending or accepted uploads. Question groups and choices also have no count cap.

A model may run out of context before reaching its image count. Retain paths for file, image or PDF reads and track what was actually inspected. A path alone cannot establish coverage. For a large skill export, a signed token exceeding 8,192 bytes uses a server-side selection manifest with the link's expiry.

### Continuing a partial result

| Operation | How to get the rest |
| --- | --- |
| Search | Follow each cursor or offset until the requested range is complete. |
| Commands and tool output | Pass the saved reference and UTF-8 byte offset to `read_output`. References survive restart and last until conversation deletion. Rerunning a command can repeat its effects. Older desktop connectors may require an update. |
| PDF or OCR | Keep the existing task ID for PDF work. Evicted pages can render again with no cumulative page cap. For recognition, follow [the next page and channel constraints](usage.md#read-a-recording-or-document). |
| Text | Resume with the returned line `offset`, or `byte_offset` for a long line. Editing uses the current file within the configured file-type limit. |
| Model request | The relay accepts an encoded body of up to 32 MiB, including image framing. Tools in a batch share the configured output page and return references for full results. |

Cloud stores the prompt window and turn checkpoint separately from the model request. Their size depends on database capacity. Stopping a large turn preserves the window and tool exchange, including any unknown outcome.

A successful exit alone cannot confirm output coverage. If recovery leaves a gap, identify the affected file, page or range, the cause and the continuation step.
