# Go package boundaries

Start with a consumer. If a Go host can use a capability by supplying its own inputs, deadlines and storage, expose it under [pkg](../../pkg). Keep account decisions, channel selection, persisted state and client workflows in the owning [business module](../modules.md). The binaries in [cmd](../../cmd) own process startup. See [embedding the runtime](core.md) for the Agent and tool APIs.

A public package can use a private implementation shared by its siblings. For example, the OCR and ASR clients share multipart uploads in [pkg/tool/internal/deepseek](../../pkg/tool/internal/deepseek). Hosts import the provider clients. They need no generated Ent client, Cloud RPC package or Clara configuration directory.

## Process entry points

| Command | Responsibility |
| --- | --- |
| [clara-code](../../cmd/clara-code) | Start the CLI, interactive terminal, ACP session or foreground device connector. |
| [clara-cloud](../../cmd/clara-cloud) | Start the Cloud service and run administrative commands. |
| [clara-container](../../cmd/clara-container) | Connect an independent Podkit node to Cloud using its registration and data directory. |

## Service lifetimes

Use `github.com/samber/do/v2` at the application entry points. Pass dependencies directly to the shared SDK. Keep request data, transactions, and per-turn values with the code that owns the operation.

- The [CLI](../../modules/cli/code/main.go) resolves a workspace and host for the terminal or ACP. Account commands load user timeouts independently. Only the foreground device command opens the connector and holds the device lock.
- [Host.Open](../../modules/coding/code/host.go) creates a fresh injector for each conversation. The model, terminal manager, channel catalog, MCP connections, task backends and core session belong to that conversation. A failed open releases the store lock. Closing one conversation leaves other ACP sessions running.
- [Cloud](../cloud/agent-modules.md) shares one Agent across requests and workers. The [container service](../../modules/containers/cloud/service.go) owns its built-in worker. A [standalone node](../../cmd/clara-container/main.go) registers its own worker and closes it after the connection loop exits.

## Host ownership

Paths in this table are relative to the repository root. Each row groups packages that make decisions for the same part of the application.

| Area | Packages | What belongs here |
| --- | --- | --- |
| Code interaction | `modules/cli/code`, `modules/terminal/code`, `modules/coding/code` | Commands, key bindings, session and project selection, ACP events, local tool choices and Cloud fallback. |
| Code configuration and storage | `modules/settings/code`, `modules/coding/code/store` | Global and project layers, manual edit reporting, model selection and local conversation history. |
| Device connectivity | `modules/devices/code`, `modules/devices/cloud` | Code login and foreground connection lifecycle, Cloud registration, endpoint permissions and account-specific routing. |
| Cloud Agent | [agent](../cloud/agent-modules.md) | Assemble the conversation, worker and tool services. Share application state with RPC and channel handlers. |
| Cloud API | `internal/server`, `internal/rpc`, `internal/apipath`, `internal/apperror`, `internal/swagger` | HTTP assembly, generated service bindings, HTTP paths, public reason codes and API documentation. |
| Identity | `modules/account/cloud`, `modules/account/cloud/authzen`, `internal/secret`, `modules/audit/cloud` | Account access, admission rules, deployment credential handling and audit records. |
| Cloud persistence and operations | `internal/store/cloud`, `internal/config`, `modules/settings/cloud`, `internal/logging`, `modules/observability/cloud` | Transactions, deployment configuration, processing limits, logs and request history. |
| Models, channels and costs | `modules/models/cloud`, `modules/channels/cloud/tools`, `modules/search/cloud`, `modules/billing/cloud`, `modules/media/cloud`, `internal/cache` | Provider selection, channel credentials, accounting, service defaults and cache capacities. |
| Files and knowledge | `modules/storage/cloud/agentfs`, `modules/storage/cloud`, `modules/knowledge/cloud` | Account mounts, attachment references, shares, object storage, revisions, library metadata and indexing policy. |
| User communication | `modules/channels/cloud`, `modules/chat/cloud/composer`, `modules/calendar/cloud`, `internal/i18n` | Bot pairing and delivery, saved message references, reminder scheduling and localized product messages. |
| Containers | `modules/containers/cloud` | Node registration, control protocol, job lifecycle and workspace storage. |
| Integration fixtures | `internal/testutil` | Test accounts, queues, database setup and Cloud service fixtures. |

## Reusable implementations

Module imports start with `clara/pkg/`. Use the package that owns the operation directly.

| Need | Package and contract |
| --- | --- |
| Terminal rendering | [tui](../../pkg/tui) handles native input, screen updates, Markdown layout and pagination. The host supplies the rows and page size. |
| Protocol transport | [core/acptransport](../../pkg/core/acptransport) handles ACP subprocesses, forms and MCP connections. [appwire](../../pkg/appwire) defines shared wire types and [appwire/desktop](../../pkg/appwire/desktop) streams device requests and replies. |
| Commands and remote files | [util/process](../../pkg/util/process) manages processes. [util/sshclient](../../pkg/util/sshclient) connects over SSH. [tool/fs](../../pkg/tool/fs) provides filesystem implementations and transfers. |
| Workspace paths | [tool/fs/workspace](../../pkg/tool/fs/workspace) resolves local, SSH, SFTP, device and container URIs. A relative path inherits its endpoint from the working directory. Cloud supplies its existing 4,096-byte limit for each decoded path before normalization and maps reserved mounts in `agentfs`. |
| Concurrent file edits | [util/filelock](../../pkg/util/filelock) supplies `Acquire`, `Try` and snapshot-checked `Replace`. Close the returned lock file to release it. [util/jsonmerge](../../pkg/util/jsonmerge) layers objects with `Overlay`, removes null-valued keys with `Patch` and preserves concurrent changes with `Apply(base, current, edits)`. |
| Cache lifecycle | [util/cache](../../pkg/util/cache) uses `Policy.TTL` and an entry count for `New` or a weight budget and weigher for `NewWeighted`. The owner calls `Close` when done. |
| ZIP archives | [util/zipstream](../../pkg/util/zipstream) walks one central record at a time. The writer spools the index separately. The caller owns both files and closes them after finalizing the archive. |
| Document headers and search | [util/frontmatter](../../pkg/util/frontmatter) splits, decodes and encodes YAML and TOML headers. [util/searchtext](../../pkg/util/searchtext) normalizes Unicode and emits words and CJK tokens. |
| Images | [tool/fs/image](../../pkg/tool/fs/image) reads EXIF and computes orientation-aware BlurHash previews. The storage host decides which metadata to persist. |
| System input and text | [util/clipboard](../../pkg/util/clipboard) reads text and images. The terminal decides how to report an unavailable clipboard. [util/emoji](../../pkg/util/emoji) canonicalizes emoji using the embedded Unicode catalog. |
| Browser origins | [util/weborigin](../../pkg/util/weborigin) parses and normalizes browser-facing HTTPS and local development origins. Cloud determines when to require a matching origin. |

## Media providers

[Code channels](../../modules/coding/code/tools/channels) and [Cloud channels](../../modules/channels/cloud/tools) convert their settings to the same provider types. The host selects a channel, resolves credentials and processing limits, and handles storage, retries and billing. See [Code tool channels](channels.md) for provider selection.

- [tool/ocr](../../pkg/tool/ocr) recognizes documents with `New` and exposes paged results with `Tool`. A host callback returns the recognized pages and the effective positive batch size. Reuse those pages for subsequent `next_page` requests. [tool/document](../../pkg/tool/document) reads and creates files through a filesystem.
- [tool/asr](../../pkg/tool/asr) accepts WAV and Ogg Opus recordings. Use `Parse` for a single recording, `Segments` to process every batch with its offset, or `Live` for streaming audio.cpp transcription. Callers can match provider failures with `errors.Is`.
- [tool/tts](../../pkg/tool/tts) streams speech using a provider snapshot. The host supplies `audio.VoiceConfig`, deadlines and an optional shared discovery cache in `tts.Config`.
- [tool/audio](../../pkg/tool/audio) holds voice settings and PCM/WAV conversion. `EncodeWAV` takes complete mono samples. `PCM16WAV` accepts interleaved channels and pads an incomplete sample. `InspectWAV` returns a view into the source buffer and `DecodeWAV` copies mono PCM.

## Verification

Run `sh scripts/check-code.sh` from the module root for shared library and Code changes. It includes every package under `./pkg/...`. Exercise the affected Cloud hosts separately when changing the adapters that supply configuration or persist results.
