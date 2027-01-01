# Configure processing limits

Use the narrowest setting that covers the operation you want to change. [Standalone Code sessions](../code/configuration.md) use their own settings. For reproducible boundary checks, see [Verify processing limits](limits-verification.md).

| To change | Open in Administration |
| --- | --- |
| HTTP and management requests, tool execution, idle Responses sockets | **System → Processing limits** (`/admin/limits`) |
| General file size, six file types, model request size, archive budgets and concurrency | **System → Processing limits** |
| Tool deadline or provider-specific input limits | **Manage tools →** the channel's **Processing limits** |
| Model wait and output idle defaults | **Model providers →** the provider's **Processing limits** |
| File transfer idle interval for a messaging account | **Chat channels →** the Telegram or WeChat binding |
| Context compaction for all built-in Agents | **System → Processing limits → Context compaction** |
| Upstream timeouts, image inputs or compaction for one model | **Manage models →** the model's **Processing limits** |

A blank field inherits the value shown as a placeholder. Enter a value to override it, even if it equals the parent today. Clear it to follow the parent again. Focus a setting name for its scope. Save each page separately. The two System pages share a revision. On conflict, reload the saved revision and reapply the change. Returning focus refreshes client settings. Running tools keep their original deadlines.

## Defaults and scope

Cloud counts file sizes and UTF-8 text in bytes. KiB and MiB use powers of two. Administrative durations are nanoseconds. Expiration timestamps use milliseconds, so heartbeat retention and idle expiry need at least 1 ms. Client durations are [reported separately](api.md#runtime-limits).

| Keys | Initial value | Scope |
| --- | --- | --- |
| `storage.max_file_bytes` | 128 MiB | General file size and the complete JSON backup on import or export |
| `pdf_bytes`, `image_bytes`, `office_bytes`, `text_bytes`, `audio_bytes`, `video_bytes` | Inherit `storage.max_file_bytes` | Each file, including uploads, Agent sources and previews |
| `zip_bytes` | Unlimited | Compressed bytes per archive extraction, import or export |
| `tree_bytes` | Unlimited | Sum of uncompressed file bytes per archive |
| `tree_entries` | Unlimited | Files and directories per archive, including implicit parents and any added extraction folder |
| `message_bytes`, `answer_bytes` | 512 KiB, 32 KiB | Message body and draft individually, or one answer |
| `quote_chars`, `history_bytes` | 8,192 characters, 4 MiB | Quote summary and recent history supplied to the model |
| `search_bytes` | 8 KiB | Search query text |
| `http_timeout` | 1 min | Ordinary HTTP requests and idle time between bytes on independent downloads. |
| `upload_idle_timeout` | Module default or current `http_timeout` | Time waiting for new upload bytes per file or archive part. Set under **System → Processing limits → File uploads**. |
| `model_request_bytes` | 32 MiB | Each incoming decoded and outgoing serialized model request, including history, tools and encoded images |
| `responses_socket_timeout` | 1 h | Idle time between requests on a Responses WebSocket |
| `reserve_tokens` | 16,384 tokens | Headroom for a model response. When the remaining window drops below this count, compaction blocks the next request. |
| `background_tokens` | 32,768 tokens | Start a background summary this many tokens ahead of the blocking threshold. Zero disables background work. |
| `keep_recent_tokens` | 20,000 tokens | Target amount of recent history to carry forward verbatim, preserving complete tool calls and results. |
| `tool_timeout` | 10 min | Each tool call, including commands and individual waits for a delegated task |
| `agent.max_concurrent_turns`, `agent.quota_concurrent_turns` | 8, 4 | Active turns across the deployment and per account |
| `task_concurrency`, `parallel_tools` | 500, 5 | Concurrent child tasks per turn and parallel read-only tools |
| `output_bytes` | 512 KiB | Tool output page budget |
| `image_pixels` | 32,000,000 pixels | Source decoding for model inputs, thumbnails and BlurHash generation at ingestion |
| `mail_bytes`, `inbox_bytes` | 1 MiB, 512 KiB | Mail processing and HTTP inbox payload |
| `tick_timeout`, `tick_retention`, `temporary_ttl` | 30 min, 7 days, 24 hours | Heartbeat execution, retained activity and temporary chat inactivity |

### Model requests

Model API calls, Agent turns, automatic titles and Code requests through Cloud use the selected route's timeouts. The provider sets the initial wait (`upstream_header_timeout`, 10 minutes by default) and optionally the output idle interval (`upstream_idle_timeout`). An omitted provider idle interval follows its wait. Each model can override either field. For a provider with a five-minute wait and one-minute idle interval, the four combinations resolve as follows.

| Model wait | Model idle | Effective wait | Effective idle |
| --- | --- | --- | --- |
| Blank | Blank | 5 min | 1 min |
| 10 min | Blank | 10 min | 10 min |
| Blank | 2 min | 5 min | 2 min |
| 10 min | 2 min | 10 min | 2 min |

The wait covers dialing, proxy CONNECT, TLS and first output. Sending request data renews the upload wait. Once sent, the request gets a full interval for the first output. Only actual text, reasoning, tool arguments or audio starts and refreshes the output idle timer. HTTP headers, heartbeats, empty events and incomplete frames do not count. A productive generation can outlast both intervals. The Responses socket idle timer stops while a request is active and starts again after completion.

A local wait expiry appears in **Request logs** as `502 upstream_timeout`. Check the attempt's phase, duration and source. A fallback before output uses the next provider's current values. After output starts an interrupted response is never silently replayed. Caller cancellation and upstream errors can still interrupt the request. Oversize requests fail with `request_too_large` at the stage that exceeds the configured byte budget. See [model requests](api.md).

### Tool requests

One execution deadline covers setup, transfers, retries, processing and result reads. Each channel can override `tool_timeout` with its own `web_timeout`, `ocr_timeout`, `asr_timeout`, `speech_timeout`, `image_timeout` or `mcp_timeout`. A longer override extends the entire operation. This includes speech discovery and WebSocket setup inside synthesis. Connection tests and manual discovery use `http_timeout` instead. A tool timeout ends the operation. Check any returned progress before retrying a write.

Commands use the tool deadline on local hosts, SSH, foreground devices and containers. A shorter explicit command timeout can return partial output. A shorter delegated wait returns the original task identifier and leaves the task running for a later wait. Connected Code sessions resolve the current Cloud channel before reading a local tool attachment. See [Code deadlines](../code/configuration.md#tool-deadlines) and [local channels](../code/channels.md).

### HTTP, storage and messaging

The HTTP interval applies per ordinary request, including model lists, authorization requests, payment calls, tool probes, pairing, quote lookup and message publication. A separate attachment transfer uses its own [progress timer](#uploads-and-attachments). A receipt wait ending does not cancel delivery. Metadata queries and file transfers have independent budgets.

| Key | Initial value | Scope |
| --- | --- | --- |
| `persist_timeout` | 5 s | Save a checkpoint, tool boundary, task state, usage record or delivery progress. A failed write can interrupt a turn or leave work pending for recovery. |
| `sqlite_busy_timeout` | 5 s | Wait for a database lock. SQLite returns busy on expiry. New and reused connections adopt the value on checkout. PostgreSQL is unaffected. |
| `channel_receipt_timeout` | 5 s | Wait for an Agent reply's delivery status. Returning a pending or sending status leaves the background delivery running. |
| `wechat_poll_timeout` | 45 s | Wait for one long poll before reconnecting or retrying. |

### Remote devices, mail and identity

Device connection checks use the HTTP interval. In-flight operations pass their own deadline through SSH setup, WebSocket control frames and container streams. Shared connections can carry several independent operations. A remote disconnect still affects the connection.

The [device status monitor](../device-agent/README.md#inspect-device-status) waits 60 seconds between a completed check and the next check of that device. After two intervals without a result, Cloud hides the readings to avoid showing stale metrics. These intervals are defined by `statusInterval` in `modules/devices/cloud/status_worker.go`. Each Cloud process runs up to `max(2, GOMAXPROCS)` checks at once to spread out SSH logins while allowing progress when one host is slow. Other checks wait for a slot. The monitor looks up desktop sessions in batches of 200 IDs to bound SQL parameters and processes every batch.

| Keys | Initial value | Scope |
| --- | --- | --- |
| `imap_dial_timeout`, `imap_idle_timeout` | 5 s, 20 s | Connect to the mailbox and wait between transfers. Incoming or outgoing bytes restart the idle timer. The automation records `imap_timeout` and retries. |
| `smtp_timeout` | 10 s | Send one verification email. Delivery failure is reported to the caller. |
| `passkey_timeout` | 2 min | Complete a new passkey challenge for registration, sign-in or reauthentication. Both the server expiry and WebAuthn request use the configured whole milliseconds (1–4,294,967,295). A browser or authenticator can stop sooner. On expiry start a new challenge. |

### Browser requests

The WebUI refreshes client settings on sign-in and focus. Server health probes and account, document, cursor, inbox, share and conversation requests with a deadline use `http_timeout`. A timed-out write may already have reached the server. Remote Nostr signing and signer authorization keep their interaction windows of 25 and 45 seconds (`web_signer_timeout` and `web_signer_auth_timeout`). The ordinary HTTP, signer and SQLite timers use whole milliseconds from 1 to 2,147,483,647 to fit their signed 32-bit millisecond interfaces.

### Upgrading saved settings

The former system-wide model, tool-category, command, browser, connection and transfer timers are ignored on load and omitted from new backups. Upgrading preserves explicit tool channel, provider and model overrides. The old speech editor's automatically stored ten-minute value is treated as inherited. An explicit ten-minute entry in `limit_overrides` is retained. Importing selected sections leaves other sections unchanged. Clear an override to follow future changes to its parent.

### Context compaction

The three token settings use the selected model's context window. Each managed model inherits the system values independently, including explicit zeroes. Clear a model field to follow the deployment setting again. Clear a system field to restore the built-in value. Child tasks use their own model's settings.

For a 128,000-token window with the initial settings, the Agent can prepare a summary once the projected request exceeds 78,848 tokens. It can use the summary at the next safe boundary if the summarized prefix still matches. Above 111,616 tokens, the Agent checks for a usable summary and compacts before proceeding. Recent messages, pending input and intact tool exchanges can change the exact number of retained tokens. Compaction updates the model context and leaves the conversation record available.

A background summary can finish after the reply. Cloud saves it only if the conversation still has the matching checkpoint. At the next preparation, an interrupted summary can restart at its recorded boundary. See [retention and recovery](../code/prompts.md#window-budgets-and-compaction).

### Archive processing

Budget compressed traffic, uncompressed space and directory entries independently in **System → Processing limits → Archive processing**. Clear a value for unlimited processing in that dimension. Actual bytes and entries determine success. An overrun fails the job before publication. File-type and destination account quotas still apply.

ZIP64 supports large offsets and counts. Each entry's versioned user metadata occupies the central directory comment, whose length is a 16-bit field. The writer reports unencodable records. Local upload parts hold up to 8 MiB. S3 uses the larger of 8 MiB and the archive length divided by 10,000, rounded up, to stay within the S3 part count. Processing continues across all parts. See [archive jobs](api.md#archive-jobs).

## Channel and model limits

Each account uses its assigned channels. Each child task resolves the limits of its own model. [Model requests](#model-requests) use provider defaults, [tool requests](#tool-requests) use the system tool timeout, and [context compaction](#context-compaction) uses the deployment token settings.

| Editor | Keys | Initial value | Scope |
| --- | --- | --- | --- |
| Web search | `web_query_runes`, `web_results` | 1,024 characters, 50 results | Query and requested results per search. The character limit also applies to personal Agent watch keywords when a search channel is available. |
| Document recognition | `ocr_pages`, `ocr_timeout` | 5 pages, inherited timeout | Pages returned per batch and recognition deadline. The first request processes the entire document. |
| Speech synthesis | `speech_bytes` | 16,000 bytes | UTF-8 text per segment. The same section controls the request timeout and maximum audio size per synthesis request. |
| Speech recognition | `asr_bytes`, `asr_seconds` | 32 MiB, 600 seconds | Dictation and file transcription segment before provider constraints |
| Model | `input_images` | 32 images | Image attachments and image views share the image count per Agent request. |
| Model | `image_output_pixels`, `image_edge` | 4,000,000 pixels, 3,072 pixels | Image area and longest edge after resizing. |

- **MCP** uses the channel’s effective `mcp_timeout`. Page through results with `read` under `output_bytes` without repeating remote actions.
- **Recognition** uses whichever byte or duration budget is reached first. Live audio.cpp counts raw mono PCM16 at 16 kHz (32,000 bytes per second). File conversion includes a 44-byte WAV header. DeepSeek adds its own 8 MiB and 120-second constraints. Billing rounds each successful segment up to whole seconds, using the submitted sample count when duration is missing.
- **Synthesis** on audio.cpp counts decoded PCM before stereo mixing. Zero removes that channel size limit. An overrun stops playback or file generation. The complete WAV still has to fit the deployment audio limit. Telegram converts rates unsupported by Opus to 48 kHz for native voice.
- **Imports** restore the exported common file size. Current backups keep overrides with their owners. [Convert older files](upgrades.md) before importing them.

## How work continues

### Uploads and attachments

The planner initially knows only the declared size and checks the largest eligible file size. Before publication Cloud checks the actual content against current limits, identifying OOXML from the archive directory. Unknown types inherit the common value. Renaming preserves the type. A lower limit leaves existing objects stored. Pages, memories and skill manifests count the complete file.

**File uploads** use the administrator's explicit duration, then the [module default](../modules.md#transfer-compatibility), then the current HTTP timeout. A value equal to the current default still counts as an override. Clear the field to restore inheritance. The runtime settings API takes nanoseconds and accepts zero to reset. A zero in `default_limits.upload_idle_timeout` indicates live HTTP inheritance. Read `effective_limits` for the resolved interval. Cloud sends effective milliseconds to the browser, rounding up fractional milliseconds. Long browser timers recheck the remaining time in multiple intervals.

The upload clock applies to files, shared files, documents, skill file edits, conversation attachments, backup imports and previews, ZIP parts and container uploads. It also applies when Cloud forwards those bytes to S3 or a container node. Only new bytes count as progress. An upload can last hours while data keeps moving. The clock stops after the body is sent or received so verification and commit can finish. Cancellation and earlier parent deadlines still apply.

**Other operations** keep their own budgets. Ordinary API requests and independent downloads use the HTTP interval. File access inside a tool shares its execution deadline. Browser-managed downloads and storage redirects leave Clara's control once handed off.

**Message attachments** inherit the HTTP interval unless the [chat binding](usage.md#chat-channels) overrides it. Telegram counts newly confirmed parts across all upload workers. Retrying the same part, waiting for a heartbeat or transferring another file gives no extra time. The shared bot applies the effective setting to the next operation on each binding. A quote lookup, attachment download and final publication have separate clocks. WeChat long polling ends before its media transfers begin.

**File size** is measured on the original payload. Telegram checks both the declared length and downloaded bytes. WeChat permits encryption padding on the wire and checks the decrypted size before storage. Both channels use the same file-type and image decode limits as Cloud. Telegram's native media formats still require a photo no larger than 10 MiB or a static WebP sticker no larger than 512 KiB. Send an ordinary file to preserve larger original bytes.

**Direct S3 uploads** separate the [signed PUT lifetime](configuration.md#connect-an-s3-bucket) from confirmation. New progress extends the time available to confirm the original upload. If a completion response is lost, [query the upload ID](api.md#library-transfers) before trying again. No attachment count applies to pending or accepted uploads. Question groups and choices also have no count cap.

A model may run out of context before reaching its image count. Retain paths for files, images and OCR sources and track what was actually inspected. A path alone cannot establish coverage. For a large skill export, a signed token exceeding 8,192 bytes uses a server-side selection manifest with the link's expiry.

### Continuing a partial result

| Operation | How to get the rest |
| --- | --- |
| Search | Follow each cursor or offset until the requested range is complete. |
| Commands and tool output | Pass the saved reference and UTF-8 byte offset to `read`. References survive restart and last until conversation deletion. Rerunning a command can repeat its effects. Older desktop connectors may require an update. |
| OCR | Follow [the next page and channel constraints](usage.md#read-a-recording-or-document). |
| Text | Resume with the returned line `offset`, or `byte_offset` for a long line. Editing uses the current file within the configured file-type limit. |
| Model request | The relay applies `model_request_bytes` to the complete request, including image framing. Tools in a batch share the configured output page and return references for full results. |

Cloud stores the prompt window and turn checkpoint separately from the model request. Their size depends on database capacity. Stopping a large turn preserves the window and tool exchange, including any unknown outcome.

A successful exit alone cannot confirm output coverage. If recovery leaves a gap, identify the affected file, page or range, the cause and the continuation step.
