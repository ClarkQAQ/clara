# Runtime limits and complete results

Set the common file size in **Administration → System → Runtime settings → Files and storage**. Open **System → Processing limits** (`/admin/limits`) to configure file types and other processing limits. An empty field shows the inherited value as a placeholder. Enter a value to override it or clear the field to resume inheritance. Each page saves its own changes. Both pages share a revision, so a conflicting save leaves the current revision intact.

New installations start at 128 MiB per file. Importing runtime settings restores the exported file size. Pages, memories and skill manifests use the text limit for the complete file. An inherited setting follows its parent on the next save. An explicit setting equal to the parent remains independent. Running tools retain their original deadlines. Reload the page or return focus to refresh the Web client after another administrator changes settings.

## Defaults and scope

The first table lists settings shared across the deployment. Sizes count bytes, including the UTF-8 encoding of text. KiB and MiB are powers of two. Durations in the administration API use nanoseconds. Expiration timestamps use milliseconds, so heartbeat retention and temporary chat inactivity require at least 1 ms.

| Keys | Initial value | Scope |
| --- | --- | --- |
| `pdf_bytes`, `image_bytes`, `office_bytes`, `text_bytes`, `audio_bytes`, `video_bytes` | Inherit `storage.max_file_bytes` | Each file, including uploads, Agent sources and previews |
| `zip_bytes` | Unlimited | Compressed bytes per archive extraction, import or export |
| `tree_bytes` | Unlimited | Sum of uncompressed file bytes per archive |
| `tree_entries` | Unlimited | Files and directories per archive, including implicit parents and any added extraction folder |
| `message_bytes`, `answer_bytes` | 512 KiB, 32 KiB | Message body and draft individually, or one answer |
| `quote_chars`, `history_bytes` | 8,192 characters, 4 MiB | Quote summary and recent history supplied to the model |
| `search_bytes` | 8 KiB | Search query text |
| `tool_timeout`, `task_wait` | 10 min each | Ordinary tool deadline and one wait for a delegated task |
| `task_concurrency`, `parallel_tools` | 500, 5 | Concurrent child tasks per turn and parallel read-only tools |
| `output_bytes`, `command_count` | 512 KiB, 10,000 | Output page budget and local script command or loop budget |
| `command_timeout` | 30 min | Common command execution deadline |
| `local_command_timeout`, `ssh_command_timeout`, `desktop_command_timeout` | Inherit `command_timeout` | Command execution on the selected host |
| `image_pixels` | 32,000,000 pixels | Source decoding for model inputs, thumbnails and BlurHash generation at ingestion |
| `mail_bytes`, `inbox_bytes` | 1 MiB, 512 KiB | Mail processing and HTTP inbox payload |
| `tick_timeout`, `tick_retention`, `temporary_ttl` | 30 min, 7 days, 24 hours | Heartbeat execution, retained activity and temporary chat inactivity |

## Channel and model limits

MCP connection tests, manual catalog fetches (including all pages), and individual Agent tool calls each use the system `tool_timeout`. The lifetime of an established SSE connection extends across calls in the same run. The system `output_bytes` setting controls each page of search results and text output. The Agent can continue with `read_output` without another remote call. MCP uses no separate channel override.

In **Administration → Tool management**, open a channel and use **Processing limits** where available. Each supported channel has its own overrides, including channels with the same provider. The account's selected channel determines which settings apply. In **Administration → Model management**, configure image inputs in the model's **Processing limits** section. Subtasks use the model selected for that task. Hover over or focus a setting name to see its scope. Clear an override to use the built-in default.

| Editor | Keys | Initial value | Scope |
| --- | --- | --- | --- |
| Web search | `web_query_runes`, `web_results` | 1,024 characters, 50 results | Query and requested results per search. The character limit also applies to personal Agent watch keywords when a search channel is available. |
| Document recognition | `ocr_pages`, `ocr_timeout` | 5 pages, 10 min | Pages returned per batch and recognition deadline. The first request processes the entire document. |
| Speech synthesis | `speech_bytes` | 16,000 bytes | UTF-8 text per segment. The same section controls the request timeout and maximum audio size per synthesis request. |
| Speech recognition | `asr_bytes`, `asr_seconds` | 32 MiB, 600 seconds | Dictation and file transcription segment before provider constraints |
| Model | `input_images` | 32 images | Attachments, image views and rendered PDF pages share the image count per Agent request. |
| Model | `image_output_pixels`, `image_edge` | 4,000,000 pixels, 3,072 pixels | Image area and longest edge after resizing. The edge also bounds PDF render width. |

On upgrade, existing channels and models receive relevant explicit overrides from runtime settings. New entries start with the built-in defaults. Backups store each override with its owner. When importing an older backup, include the relevant tool channels or models with the runtime settings to transfer their overrides. Cloud no longer caps the number of questions in a batch or choices in each question.

For audio.cpp recognition, the smaller of the channel byte and duration budgets determines each segment. Live dictation counts raw 16 kHz mono PCM16 (32,000 bytes per second). File transcription counts the converted PCM and its 44-byte WAV header. The DeepSeek limits of 8 MiB and 120 seconds apply only to DeepSeek. Each successful segment rounds up to whole seconds for billing. When the server omits duration, Cloud uses the submitted sample count.

For audio.cpp synthesis the audio size setting counts decoded PCM bytes per request before stereo mixing. A value of zero removes this channel limit. Exceeding it interrupts playback or fails file creation. The deployment audio file limit still applies to the complete generated WAV. Telegram converts sample rates unsupported by Opus to 48 kHz for native voice messages.

## How work continues

- The composer does not impose an attachment count. Each accepted file keeps its own path. Images can exceed the space available in a single model request even below the image count. The Agent can read remaining content through file, image and PDF tools as needed. An attachment path alone is insufficient evidence of inspection.
- Pending direct uploads do not consume an attachment count allowance. Unconfirmed staging objects are cleaned up after the signed upload and confirmation window expire.
- The upload planner only knows the declared size. It uses the largest eligible file size for preflight. The server checks the content against the current setting before publishing. OOXML identification uses the archive directory. Unknown content inherits the common size. Changing a filename preserves the content type. Reducing a limit leaves existing objects stored. A failed direct upload can be completed again while its session is valid.
- Large skill exports keep the selection in a short-lived server-side manifest when the signed download token would exceed 8,192 bytes. The selection expires with the download link.
- Continue a long PDF task using the existing task ID. Rendering has no cumulative page budget. The renderer may evict a cached page and render it again. For recognition and speech, the provider can impose a smaller request size or duration. See [speech and documents](usage.md#search-speech-and-documents).
- Follow search cursors and result offsets until the requested range is complete. For saved tool output, pass the returned reference and UTF-8 byte offset to `read_output`. Cloud keeps that content in the conversation and removes it with the conversation. Repeating a command to retrieve more output can repeat its side effects. Older device connectors can report incomplete output and may require an update.
- The relay accepts encoded requests up to 32 MiB, including image encoding and framing. The model context can fit less. Cloud budgets a separate 8 MiB for serialized context state and 48 MiB for the run checkpoint. Tools in a large step share the inline output budget and can return references to preserve complete results outside the checkpoint. A stored reference remains usable after restarting the host.
- Ordinary text reads use `byte_offset` for continuation. Anchored editing requires an intact version of the file. Each snapshot can occupy up to 32 MiB, half of the editor’s 64 MiB cache. Larger files remain readable in pages within the file-type setting.
- Routine paging and successful recovery need no user alert. If a failure changes the result, identify the affected file, page or range, the cause and how to continue. A successful exit code alone does not establish that every output byte arrived.

Independent Clara Code sessions use [local settings](../code/configuration.md). Cloud runtime settings apply to the Cloud deployment.

### Archive processing

Set independent limits under **System → Processing limits → Archive processing** to budget transfer size, temporary disk use and directory processing. Clear an override to restore unlimited processing. The server checks actual bytes and entry counts. An overrun fails the job without making partial results available. File-type limits and destination account storage quotas still apply.

The 64-bit extension of the `.zip` format covers large offsets and entry counts. Each central directory record uses a 16-bit length for its comment, which holds versioned user metadata for that entry. The writer reports an error if it cannot encode a record. Local uploads use chunks of up to 8 MiB. S3 multipart uploads use the larger of 8 MiB and the archive length divided by 10,000, rounded up, to fit the S3 part count. A batch or part boundary never truncates the input.
