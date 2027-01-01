# Build a Clara Cloud client

Start [Cloud](README.md) and choose the interface that matches your client. Substitute your server's origin for `http://localhost:8080` throughout.

| Interface | Base path | Credential |
| --- | --- | --- |
| Web app and administration | `/api/rpc/cloud.v1.<Service>/<Method>` | Session from `Login`, with administrator role for admin calls |
| Library, transfers and archive jobs | `/api/library` and `/api/transfers` | Account session |
| Public model gateway | `/api/v1` | Account API key from **Settings → Security** |
| Clara Code | `/api/desktop` | [Desktop sign-in](#clara-code-sign-in) token |
| HTTP automations | `/api/automations/<rule-id>/inbox` | [Rule token](usage.md#send-an-http-event) |

## Try your first request

This anonymous Connect request returns the sign-in options enabled on the server.

```sh
curl -fsS http://localhost:8080/api/rpc/cloud.v1.CloudService/GetAuthMethods \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -d '{}'
```

1. Open [RapiDoc](http://localhost:8080/api/rpc/swagger/) or the [Swagger JSON](http://localhost:8080/api/rpc/swagger/api.json). Run `Login` with a local account, enter `Bearer <session-token>` in the authorization field and try `GetAccount`.
2. Alternatively, open [api.http](../api.http) in an HTTP client. Set the host and test credentials, run `Login` and copy just the token into `@token`. Use a Connect client for streaming responses and resume with the method's documented cursors.
3. Handle Connect status and `cloud.v1.ErrorDetail` reasons and parameters. For HTTP, check `Clara-Error-Code`. Use stable identifiers for localization and the English summary for diagnostics.

Each account has one public model key. Copy it with the base URL in **Settings → Security**. On a restored digest-only key, `GetAPIKey` with `readOnly: true` preserves the key and returns metadata. Omitting that flag issues a replacement if the secret is unavailable.

### Generate clients

Edit [the Protobuf contracts](../modules.md#contracts-and-data), then install Buf with `(cd web && bun install --frozen-lockfile)`. Both generators lint [the module](../../buf.yaml) before running local plugins.

- `go generate ./cmd/clara-cloud` uses [buf.gen.yaml](../../buf.gen.yaml) and the plugins pinned in `go.mod` to generate Go Protobuf and Connect code, Swagger JSON and `docs/api.http`.
- `(cd web && bun run generate:rpc)` uses [web/buf.gen.yaml](../../web/buf.gen.yaml) to generate TypeScript. The frontend `dev` and `build` commands run this step first.
- `go generate ./...` runs both generators and builds the web assets embedded in the Go binary.

## Reverse proxies and the WebUI

Forward `/api` with the original `Host` and port. When terminating TLS, replace `X-Forwarded-Proto` with the external scheme and route service access through that proxy. Vite uses `CLARA_DEV_BACKEND` (default `http://127.0.0.1:8080`). The frontend, Vite and Go share [the route table](../../web/app-routes.json).

| Traffic | Proxy behavior |
| --- | --- |
| Model relay, [devices](#desktop-connections) and [dictation](#live-dictation) | Pass WebSocket upgrades and keep long-lived connections open. |
| `/api/rpc/cloud.v1.CloudService/StreamMessageSpeech` | Forward chunks and disconnects. For NGINX use `proxy_buffering off`. When the first frame sets `wait_for_completion`, the client buffers PCM until successful completion. |
| `/manifest.webmanifest` and `/service-worker.js` | Serve from the same origin and build as the app shell and assets. Installation works on HTTPS or localhost. The app checks `/api/health` and offers updates under **Settings → App**. |
| [`/.well-known/change-password`](https://www.w3.org/TR/change-password-url/) | Forward GET and HEAD. Cloud redirects with 307 to `/settings/security/password`, which opens after sign-in. Keep unknown well-known paths at 404. |
| [Payment notifications](payments.md) | Preserve the form body and allow callbacks without a browser sign-in redirect. |

## Account names

Display `Account.effectiveDisplayName`. This resolves the saved `displayName` or the [current default](usage.md#account-and-sessions). Use account IDs for permission checks. Clear `displayName` through `UpdateAccountName` to resume following the default. Storage members and owner labels also use effective names. A public invitation preview includes only a name the owner explicitly set.

## Chat file location

Read `chatFolderId`, `chatFolderPath` and `chatFolderVersion` from `GetPreferences`. The initial path is `/对话文件` and the ID can be empty until first use. Renames and moves keep the ID.

Call `UpdateChatFolder` with `{"folderId":"<folder-id>","version":"0"}`, replacing the version with the one just read. Pass an owned folder ID, `root` for the library root or an empty ID for the default. Saving or deleting that folder increments the folder version.

## Account language and home greetings

Read `locale` and `localeVersion` independently from `GetPreferences`. For example, a new account can call `UpdateLocale` with `{"locale":"en","version":"0"}`. Use `en`, `zh-CN` or an empty locale to clear the choice. On first sign-in the [browser selection](usage.md#language) initializes an unset locale. A saved locale applies across devices.

Both preference updates return `preferences` and advance only their respective versions. On `ABORTED` with `preferences_conflict`, reread before retrying. An invalid target or language gives `INVALID_ARGUMENT` with `preferences_invalid`.

`GetHomeGreetings` returns lines in file order. Translate by index only when `usesDefaults` is true. Otherwise show each line as saved, including individual lines matching a built-in greeting. See [greeting storage](storage.md#account-language-and-home-greetings).

## Page events

Open one [`CloudService.WatchPageEvents`](../../modules/cloud/proto/cloud/v1/page_events.proto) stream per signed-in browser tab with an empty request. Cloud registers the account listener before sending the connection ID and a versioned preferences snapshot. Notifications originate in the Cloud process that owns the database. Writes publish after commit. A `changes` frame can combine several topics and repeated changes to one topic.

Call `SetPageSubscriptions` with the connection ID and the complete set of active views. For example, a tab displaying a conversation can send the following request.

```json
{
  "connectionId": "page_…",
  "subscriptions": [
    {"key": "sidebar", "workspace": true},
    {"key": "chat-1", "timeline": {"id": "chat_…", "after": "123"}}
  ]
}
```

Keep the key of an unchanged view. Omit a key to stop its subscription and use a new key when changing its arguments. Serialize these calls. Responses carry the matching key. A keyed `end` carries a Connect code and an optional error detail. It ends only that view. Existing standalone watch RPCs remain available.

- **State.** Apply preferences by group version. Refresh visible data on connection and on matching topics. Keep filters and reload the visible pages in cursor order so removed rows and rows that leave a filter disappear. A topic identifies a snapshot to refresh. Its presence conveys no edit count.
- **Account.** Listen for `profile`, `preferences`, `voice`, `greetings`, `security`, `security-history`, `api-key`, `sessions`, `billing` and `usage`. Key rotation sends only an invalidation. Request start, completion and deletion invalidate the affected account's usage. A tier change can also change model visibility and storage quota.
- **Workspace.** Topics include `calendar`, `automations`, `automation-runs`, `automation-inbox`, `activity`, `tasks:<task-id>`, `library`, `sharing`, `archives`, `devices`, `containers`, `terminals`, `channels`, `pairing`, `models` and `config`.
- **Administration.** Admin pages also receive `admin-accounts`, `admin-audit`, `admin-feedback`, `admin-blobs`, `admin-retention`, `admin-redemptions`, `admin-billing` and `admin-devices`. Lists that include the signed-in administrator also listen to the corresponding personal topics. Use the authorized read RPCs for records and details.
- **Answers.** On `answerAfter`, open `WatchConversation` with the same conversation ID, `answerOnly=true` and that exclusive cursor as `after`. This stream supplies `text.delta` and `reasoning.preview`. Match previews by conversation, turn and sequence. Stop accepting them when the final message arrives on the page timeline. Queue, plan, feedback and run state also arrive on the page stream.
- **Other views.** Use `document`, `shares`, `entry` and `logs` with their existing request messages and individual cursors. See [collaborative editing](collaboration.md). For WeChat and Codex authorization, use `wechatId` and `loginId`. Tabs viewing the same attempt share one Cloud worker. Cloud waits 1.2 seconds between pending WeChat checks. Codex device login follows the provider interval and browser login waits for its callback. The worker stops when the last subscriber leaves.
- **Recovery.** Cloud sends a heartbeat every 15 seconds. The WebUI reconnects after 45 seconds without a frame so a stalled link cannot leave views silently out of date. On reconnect, use the new connection ID and the last applied cursor for each view. Reload the affected snapshot when a cursor can no longer be used. Keep 64-bit cursors as strings in JSON.

Cloud refreshes channel workers after binding and tier changes and at subscription boundaries. Queue inserts, retries and removal of a blocking delivery wake the sender after commit. A temporarily unavailable adapter retries after one second. A failed binding lookup retries after two seconds. Idle queues do not read the database on a timer. Receipt waits observe committed delivery and timeline changes until cancellation or the configured channel receipt timeout.

A request waiting for a container start observes the same committed container changes as the page. Grant expiration and cancellation can interrupt the wait. Node sampling and job scheduling continue independently of open pages.

Terminal output and audio keep their own transports. For hosted terminals with a read-only sampling interface, Cloud checks an idle running window every two seconds to detect exit and foreground changes without a viewer. Foreground reads postpone this check. Opening more tabs does not multiply the sampling rate.

## Messages, search and pages

- **Send.** Reuse `request_id` for retries of `SendMessage` and `SendClaraMessage`. For plain text omit an identical `draft`. For inline references send `composer_content` alone. Older clients may include both. `message_bytes` and `answer_bytes` count decoded UTF-8, excluding JSON overhead, attachment paths and generated skill instructions.
- **Search.** Set `group_by_conversation=true` on `SearchMessages` for the sidebar. Ungrouped pages contain up to 50 messages, newest first. `ListFiles` searches default to 500 entries. Pass `next_cursor` back as `cursor` until empty. `search_bytes` applies to the query. Page results deduplicate IDs across grants.
- **Page chats.** In `CreateConversation` set `meta.context.kind` to `knowledge` and `meta.context.pageId` to a page ID. Multiple chats can target a page. Only a proposal creates a plan. Loading message text does not. See [agent decisions](agents.md#collecting-decisions).
- **Feedback.** Set `SetMessageFeedback.feedback` to positive, negative or `MESSAGE_FEEDBACK_UNSPECIFIED` to clear it. `ListAgentTicks` returns personal run summaries and deliveries linked by turn ID.
- **Automations.** `inbox_bytes` counts the entire HTTP body (413 on excess) or the combined UTF-8 subject, topic and body in `AddAutomationMessage`. `temporary_ttl` and `tick_retention` use milliseconds.

### Pending messages

Use `mode=steer` for the next tool boundary or `mode=queue` for the next turn. `GetMessageQueue` and the timeline share a versioned queue. Keep each submitted message's `id`, `mode` and `submission_sequence` until delivery. Match the timeline's `send_key` to the pending row above the composer so a delivered message appears only once. The `steer` event marks its actual position in a running conversation.

Use `UpdateMessageQueue` with `action=withdraw`, the message ID, the observed queue version and a stable request ID. Edit and withdrawal both return the original draft. An explicit user stop puts pending user IDs in `MessageQueue.returned`. To claim them on one client, omit the message ID and send `action=take_all`. The server returns every claimed draft in `UpdateMessageQueueResponse.returned` in submission order, in one transaction. Use `action=take` and a message ID to claim a single input in `withdrawn`. A competing claim or delivery can cause `ABORTED`. Refresh instead of restoring another copy. Retry an uncertain response with the same request ID and version.

### Reconstruct a timeline

For ordinary and temporary chats, the latest `GetTimeline` snapshot (`before=0`) can include `prompt_suggestion`. When a turn completes, `pending=true` and an empty `text` indicate that this server is predicting a draft for `turn_id`. A ready suggestion has nonempty `text` and `pending=false`. Only ready suggestions survive a server restart. Personal Agent timelines never include suggestions.

Refresh the latest snapshot on turn completion and on each empty `prompt.suggestion` event. Replace the suggestion or clear it when the field is absent, including after a failed or empty prediction. Ignore this field on older pages. Reconnecting or reading snapshots never generates another prediction. Set `ComposerSettings.prompt_suggestions` through `UpdateComposerSettings` with the current composer version. Predictions start enabled. Omitting the field on later writes preserves the saved choice.

Read `process` on the `GetTimeline` or `GetClaraTimeline` page containing the new user message. The stream sends matching `model.selection` events with empty `turn_id`. Changes compare consecutive messages as they enter the timeline, including queued messages. A preference change alone produces no event.

Place `model_change` after `after_message_sequence` (zero goes first). Preserve event order for ties. At a branch, inherited changes go above the divider and local ones below it. Compare `previous` and `current` by alias and runtime mode, falling back to reasoning effort for an empty mode.

A timeline section starts after visible assistant text or a delivered message. Keep the message outside its section's disclosure. Use `steer` in ordinary conversations and `delivery` in personal conversations to place the corresponding message batch. A pending queue item has no delivered position yet.

- Order events by sequence. `created_at` is in Unix milliseconds. Match a result to the call at `tool.call_sequence`. Resolve nested calls using the enclosing `parent_call_id` and `script_id`. A resumed script may acquire a new call ID while retaining the same script ID. A missing parent on an old event does not imply a relationship.
- `tool.output` carries a UTF-8 `delta` at a byte `offset` for one call. Deduplicate repeated events after reconnect. A completed result replaces those provisional events with a durable reference. `output_bytes` reports the captured length. An exit code and capture completeness are independent.
- Fetch `GetToolCallDetails` with the conversation ID and call sequence. Start at offset zero and concatenate output pages until `has_more` is false, passing `next_offset` unchanged. The first page includes the input. The server uses the configured tool output byte budget per page and ends on a UTF-8 boundary. The ten-line Web preview is independent of that budget. An `incomplete` capture or an older truncated result can still be inspected. Do not repeat the tool to fill it.

## Library transfers

Use the returned `libfile_` ID for files and folders in selectors, URLs and transfers. `PagesService` creates documents with a parent folder ID and uses page IDs thereafter. `WatchPage` presence includes the effective role. The text limit includes front matter. See [collaborative editing](collaboration.md).

| Request | Client behavior |
| --- | --- |
| `GET /api/library/entries` | Keep filters and `sort=modified` (default) or `natural` when resuming with `nextCursor` as `cursor`. Continue through pages of up to 50 entries. Use `view=favorites` for saved items. |
| `GET /api/library/entries?category=folders` | Lists visible folders across the library, including shares. `parentId` restricts results to direct subfolders. Excludes skills and their internal directories. |
| `GET /api/library/entry?id=<id>&actions=1` | Check `canExtract` for archives. Extraction needs access to the parent directory. |
| `ListTrash` | Pass `next_page_token` as `page_token` even if the previous last item was purged or restored. |
| `POST /api/transfers/uploads` | Supply the target and byte size. Both modes return `idleTimeoutMs` for the upload. For `relay`, send the body to the returned URL. For `presigned`, keep `uploadId` and start the signed PUT with the supplied headers before `expiresAt` (Unix milliseconds). |
| `POST /api/transfers/uploads/:id/progress` | Report the cumulative number of bytes uploaded, for example `{"bytes":65536}`. Only larger values up to the declared size extend confirmation. The browser reports increases at half the shorter of the HTTP and upload idle intervals, and on the last byte. |
| `POST /api/transfers/uploads/:id/complete` | Submit `{}` after a successful PUT. Cloud verifies and publishes the staged object. Repeating completion for the same ID returns the original revision. |
| `GET /api/transfers/uploads/:id/status` | Read the original result without publishing again. A pending upload returns HTTP 202 with `progressBytes` and `size`. A completed upload returns the same ETag and response as completion. An expired or inaccessible upload returns HTTP 404. |
| `POST /api/transfers/downloads` with `purpose: "read"` | For `instructions` and `resident_instructions`, `defaultText` holds the new-account template. The URL and revision identify the saved file. To restore defaults, upload the template with that revision. |

The [upload idle timeout](limits.md#uploads-and-attachments) counts only time waiting for new bytes. Older plans without `idleTimeoutMs` use the client upload setting, falling back to the HTTP interval. An idle request body returns HTTP 408 with `Clara-Error-Code: upload_idle_timeout`. An incomplete or disconnected body returns `transfer_interrupted` when the connection can still carry a response. Cloud logs the request ID, reason and declared and received byte counts. A declared length of −1 means unknown.

Configure presigned PUTs with the final storage URL. The browser checks the response URL before confirming a direct file or ZIP part upload. An HTTP redirect can reach its destination before the browser reports the mismatch. Clara skips confirmation on mismatch.

After losing a completion response, query the same upload ID. HTTP 202 means confirmation is still pending. A failed status request or missing session can leave the result uncertain. Check the destination before retrying a write. Empty progress bodies and `{}` carry no byte count and are rejected by default.

Use OKF `title` and `description` when present. Entry lists and details return `creatorId` and `creatorName` alongside `ownerId` and `ownerName`. With no creator ID use the owner's name. With a creator ID and no name show an unresolved account. Access still depends on ownership and grants. Folder `sharing` is `outgoing` for owners with a member or active link, `incoming` for direct recipients and absent for inherited access alone. Check `role` and `shareId` for actual access.

For messaging integrations, `ListChannels` returns the optional `transfer_timeout_ns` for each Telegram or WeChat binding. On `PutChannel`, include the binding ID and current enabled state. A positive duration in nanoseconds overrides the file idle interval. Zero resets inheritance. Omitting the field preserves the saved setting.

### Archive jobs

Authenticate requests to `/api/library/archives` with the requesting account's session.

| Method | Query | Operation |
| --- | --- | --- |
| POST | None | Send `operation`, `name` and either `ids` for `export` or `target` and byte `size` for `import` or `skill`. Use `root` for the library root. |
| POST | None | Send `{"operation":"extract","ids":["<entry-id>"]}` to queue extraction of one stored `.zip` file. The server derives the name, size and target from the entry. |
| POST | `id`, `action=part` | Request the next part size, `idleTimeoutMs` and any presigned PUT URL. |
| POST | `id`, `action=progress` | For a presigned part send `{"offset":0,"bytes":65536}` with its confirmed start offset and cumulative bytes sent within this part. A larger count within the part extends retention for the active owner’s upload. Only confirmation advances the offset. An optional [legacy heartbeat](../modules.md#transfer-compatibility) accepts an empty body for an active presigned upload without reporting bytes. |
| PUT | `id`, `offset` | Stream a relay part at the confirmed byte offset. For a direct upload send `action=confirm` and `etag` after the storage service accepts the part. |
| GET | `id` or `cursor` | Read one job or list recent jobs. The last displayed ID continues a list. |
| GET | `id`, `action=conflicts`, `cursor` | Read conflicting paths. The last displayed path continues the list. |
| POST | `id`, `action` | Apply `skip`, `overwrite` or `rename` to all conflicts, `cancel` an unfinished job, `retry` a failed job, or request `download` after export. |
| POST | `action=clear` | Hide all `done`, `failed` and `cancelled` jobs from the caller’s list across all pages. Returns the number newly hidden. Cached downloads keep their original expiry. Retrying a failed job by ID makes it visible again. |

Lists use 50 rows plus lookahead. Imports start in `uploading`. Follow `queued`, `running` and optional `waiting` until `done`, `failed` or `cancelled`. Check the job after a disconnect. A relay part is staged separately and committed only if the owner, state and offset still match. Read the confirmed offset or the queued job state before resuming. Import publication and completion commit together. Direct upload confirmation queues multipart completion. Recovery checks the remote object first. Extraction skips upload and creates a uniquely named sibling folder.

### Library grid previews

Cache by `imageRevision`. Listings, details, covers, trash and `purpose: "preview"` downloads can include `blurhash` with oriented `imageWidth` and `imageHeight` in pixels. All three are absent without a stored hash. Preview grants exclude EXIF fields.

| Request | Result |
| --- | --- |
| `POST /api/library/grid-previews` with JSON arrays `ids` (library folder IDs) and/or `trashIds` (IDs from `ListTrash`) | A JSON object keyed by the supplied IDs. Missing or inaccessible items are omitted. A preview contains `id`, `kind`, `name` and optional `title`, `description`, `imageRevision` and `cover`. A folder's `cover` contains up to three immediate image or OKF previews. |
| `GET /api/library/thumbnail?id=…` | A still image with the response MIME type and a longest edge of at most 512 pixels. For a deleted file or a deleted folder's cover, use the preview's file `id` and include the enclosing `trashId`. |

Preview responses use `Cache-Control: private, no-store`. Keep a file icon for a missing image or expired grant (404), invalid data (400) or an oversized source (413). See [preview storage](storage.md#library-grid-previews).

## Runtime limits

`GetRuntimeSettings` returns `limit_overrides`, `default_limits` and `effective_limits`. The defaults are resolved without per-feature overrides. The effective map includes file-type settings inherited from the general storage limit. The tool deadline includes setup and command execution. See [keys, units and scope](limits.md). Send `UpdateRuntimeSettings` with the current revision and `patch.limit_overrides`. An absent key preserves the stored value. For `reserve_tokens`, `background_tokens` and `keep_recent_tokens`, zero sets an explicit count and `-1` restores inheritance. All other keys use zero to clear an override. Positive integers set overrides. Unknown keys and other negative values reject the transaction.

`ListModelChannels.default_limits`, `ListManagedModels.default_limits` and `ListToolChannels.default_limits` return the defaults for each editor, with durations in nanoseconds. Their editors submit `limit_overrides` on the corresponding entity. A model wait with no explicit idle interval supplies both intervals. A model with neither field uses its provider’s pair. Each fallback attempt resolves its own channel. See [model request precedence](limits.md#model-requests) and [tool channel inheritance](limits.md#tool-requests). `DiscoverChannelModels`, `StartCodexLogin` and `DiscoverMCPTools` use the current system HTTP timeout. Each Put operation replaces its entity's overrides. Omit a key to inherit or use the same reset value as in the system patch. Omitting the override map in a current v1 runtime settings backup preserves the destination overrides. A present empty map restores inheritance.

Authenticated clients can call `GetClientLimits` to obtain the subset needed by the UI. Client durations use milliseconds. Before login, `GetClientLimits` with `web_timeouts_only` set to true returns only the [browser request timeouts](limits.md#browser-requests). File-size errors return HTTP 413 with `Clara-Error-Code: file_size_limit`, `Clara-File-Kind` and `Clara-File-Limit` in bytes. An optional `kindHint` on upload preparation can improve the rejection message. Only the content determines the final type.

## Model gateway

Send a Clara account API key as `Authorization: Bearer <key>`. Use `GET /api/v1/models` to list managed aliases enabled for the API and available to the account. An administrator can connect a [Codex subscription](configuration.md#codex-oauth-channels) to the same alias used by the built-in agents and Clara Code.

| Path under `/api/v1` | Request | Result |
| --- | --- | --- |
| `POST /responses` | `{"model":"coding","input":"Hello"}` | A response object, or Responses events with `stream:true` |
| `POST /chat/completions` | `{"model":"coding","messages":[{"role":"user","content":"Hello"}]}` | Chat choices, or chunks with `stream:true` |
| `GET /responses` with WebSocket upgrade | One `response.create` JSON frame per turn | One JSON event per frame |
| `POST /responses/compact` | Model and input for a provider supporting native compaction | A `response.compaction` with opaque output items |

Cloud accepts JSON and zstd-encoded JSON. The [model request budget](limits.md) applies to the decoded HTTP body or WebSocket message and to the serialized upstream request after conversion. It defaults to 32 MiB. In a matching protocol, the gateway passes through provider options, applies the channel parameters and model output limit, and returns the managed alias. For a Codex channel, Cloud requests streaming Responses with `store:false`, includes encrypted reasoning and assembles non-streaming results from the terminal response. The upstream uses JSON over WebSocket or zstd-compressed JSON over HTTP with SSE. A transport failure before the first event can switch to HTTP. The gateway does not request a second generation after receiving an upstream Codex event.

When a managed model has an [All requests prompt](configuration.md#model-prompts), the gateway adds it once per upstream request after protocol conversion. For Responses, including WebSocket turns and native compaction, it precedes the existing `instructions`. For Chat Completions it precedes the caller's messages as a `developer` message. The final size check includes this text. The **Agent only** prompt never applies to public API calls.

### Conversion and errors

Cloud translates text, developer messages, supported media, structured output and function calls when the destination can express them. A request requiring a lossy conversion returns HTTP 400 with `error.code` set to `conversion_error` and the affected field in `error.message`. For example, Chat `n:2` needs a Chat upstream. Known incompatibilities fail before balance reservation and leave the active route unchanged. A rejection of native compaction never triggers a summary model call.

A Responses stream ends with `response.completed`, `response.incomplete`, `response.failed` or an error. Inspect `incomplete_details` before using a truncated result. A bare `[DONE]` cannot finish a Responses turn. For Chat streams, check the finish reason on every choice and request `stream_options.include_usage` to receive the final usage chunk. Once output has been sent, a subsequent failure is reported in the stream.

### Continuation and compaction

Send `previous_response_id` with only the new input. Cloud scopes history to the account and alias. The in-memory history holds up to 512 entries and 64 MiB per store. Reconstructed inputs share the current request budget. Oldest entries are evicted first. A missing or nonportable context returns `previous_response_not_found`. Resend the complete input without the ID. There is no persistent response lookup API.

On WebSocket, send `{"type":"response.create","model":"coding","input":"Hello"}`. Omit HTTP streaming options. Cloud handles turns serially. A `generate:false` frame warms the connection locally and returns an empty result with zero usage. The default WebSocket history and explicit `store:false` are connection-local. A failed continuation evicts the referenced local entry. The idle timer `responses_socket_timeout` defaults to one hour. It pauses during requests and restarts after each turn. Reconnect after `websocket_connection_limit_reached` and supply full history. HTTP `store:false` creates no reusable response ID.

The Codex transport may reuse an idle upstream socket for the same account, alias, channel credential and session. It sends a delta only when the request settings and complete history prefix match. The pool uses the same idle interval to retire unused sockets and cached HTTP fallback decisions. A later turn can send its full input on a fresh connection.

After compaction, start a new chain with the returned `output` items followed by the next input. Omit the old response ID. Local context management in Clara Code and the built-in agents is independent of this endpoint.

### Administrator authorization

Call `StartCodexLogin` with `method` set to `browser` or `device_code`. Subscribe to the returned `draftId` as `loginId` on the [page event stream](#page-events). For remote browser login, submit the callback URL in `FinishCodexLogin.callbackUrl`. Clients without a subscription can still call `FinishCodexLogin` at the returned `interval` in seconds. When the status is `authorized`, send the draft ID as `keys[].oauthDraft` in `PutModelChannel` with `kind: "openai-codex"`. Keep an existing key ID when reauthorizing. Omit the draft to retain a saved grant. Use `CancelCodexLogin` to discard an unsaved authorization. The administrator editor reads status and account identifiers. The [v1 transfer](upgrades.md#transfer-codex-authorizations) carries the complete credentials.

## Tool channels

Manage channels with administrator calls to `ListToolChannels`, `PutToolChannel` and `DeleteToolChannel`. Omit ID on creation. Send ID and current revision for an update or deletion. Omit `secret` to keep a key. Responses expose `hasSecret`. Each channel has its own `enabled` flag.

Send the full `UpdateBillingCatalog` with channel IDs or disabled rights in `plans[].tiers`. The public catalog and account overview report effective availability. Usage records separate `kind` and `quantity`. See [billing units](configuration.md#tool-channels).

For image generation, set `kind` to `image`, `provider` to `sdcpp`, and `endpoint` to an sd.cpp HTTP base URL. `model` and `secret` are optional. Assign `rights.image.channelId` to eligible tiers.

### Speech recognition and playback

For audio.cpp, set `provider` to `audiocpp`, `kind` to `asr` or `speech`, and `model` to one registered ID. The admin RPC `DiscoverAudioModels` accepts `endpoint` and `kind`. Pass `model` for speech to also fetch `builtinVoices` and `voices`. A `warning` identifies a failed source when the other is available. In `voice.voices[]` set `alias`, `id` and `builtin`. A preset with an empty ID uses the server default. Set `voice.sampleRate` and `voice.channels` together or omit both. See [channel configuration](configuration.md#audiocpp).

`RecognizeSpeech` accepts one complete recording in `audio` and returns `text` and `durationMs`. The account needs an active `asr` channel. Use binary Connect for the WebUI or base64 for the JSON representation of the bytes. Use `GetClientLimits` to size each recording by `asr_bytes` and `asr_seconds` (32 MiB and 600 seconds by default). Include encoding overhead when configuring a reverse proxy. The server splits each recording as required by the channel and combines the transcript and duration in order. The RPC creates no conversation or attachment.

### Live dictation

When `GetClientLimits.liveDictation` is true, open a same-origin WebSocket at `/api/asr/live`. Send `{"token":"<session token>"}` as the first text frame. Cloud resolves the account's current recognition channel and checks model capability.

1. On `ready`, send binary frames of mono 16 kHz signed little-endian PCM16 with complete samples. Retain audio until `accepted`. On `offline` or a failed handshake before sending audio, use `RecognizeSpeech` with WAV segments when recording stops.
2. Updates are JSON objects with a `type`. Within a segment, `partial.text` replaces the provisional display, `delta.text` appends to committed deltas, and `done.text` replaces the entire segment. Missing text means an empty string. Keep completed segments across subsequent `accepted` events.
3. Send the text frame `stop` to flush the last segment. Wait for `finish` before using the final transcript. Close the socket to cancel. An `error` frame includes a `reason` code. After an interruption keep only completed segments and avoid replaying submitted audio.

Forward WebSocket upgrades to Cloud. Between Cloud and audio.cpp, allow full-duplex HTTP/1.1 chunked uploads and disable request and response buffering for [live transcription](https://github.com/0xShug0/audio.cpp/blob/main/app/server/api.md#post-v1audiotranscriptionslive). Speech playback uses `StreamMessageSpeech` with mono PCM16 at the returned sample rate.

## Payments

1. Administrators use `ListPaymentApplications` for notification URLs and `PutPaymentApplication` with the current revision to edit settings. Omit unchanged keys. The response reports configured state.
2. Select an available provider from `PreviewBillingOrder.methods`. Inspect `unavailableReason` for disabled options. Omit the provider for zero due.
3. Retry `CreateBillingOrder` with the same purchase, provider and idempotency key. Follow `redirectUrl` when present. Use the original ID with `ManageBillingPayment` to `refresh`, `continue` or `cancel`.
4. Read `order.state` and `order.refundState` separately. Browser returns cannot grant credit. Admin lists (`ListBillingOrders` and `ListBalanceEntries`) include the current `accountReference` label alongside the stable `accountId`. Personal lists omit that reference.

Alipay sends a form POST to `/api/payments/alipay_vibe_pay/notify`. Forward it without a login redirect or body rewriting. Cloud verifies the signed fields and acknowledges accepted notifications with HTTP 200 and the exact body `success`. See [payment setup and recovery](payments.md).

## Connection management

Use `RuntimeAccountSettings.ssh_enabled` to switch SSH deployment-wide. Omission preserves the setting. While off, `ListDevices` returns desktop devices, managed terminal metadata and the flag. SSH operations and connection probes return `ssh_disabled`. A status read can still return cached specifications with this reason. An administrator can still edit settings. `AdminListDevices` with `account_id` reads device state without key creation. Other `Admin` variants also add `account_id`.

`GetDeviceStatus(kind, id)` reads the latest automatic check for one installation (`desktop`) or SSH alias (`ssh`). `AdminGetDeviceStatus` also takes `account_id`. Reads do not dispatch device commands. Cloud refreshes the [saved check](../device-agent/README.md#inspect-device-status) independently of browser requests. `ListDevices` and `AdminListDevices` include the same SSH connection summary in `Device.status`. The top-level `Device.checked_at`, `connected` and failure fields describe the manual SFTP probe only.

- `connection` separates access (`enabled`) from `state` (`online`, `offline`, `unknown`). `checked_at` records completion of an automatic check, including failures. `last_seen_at` records the latest desktop connection change or successful SSH status or SFTP check. All timestamps use Unix milliseconds.
- `spec` contains the OS, architecture, hostname, logical CPU count, home volume and memory and disk capacity in bytes. `spec_sampled_at` timestamps the last complete specification. A failed query preserves that snapshot. Changing a login or SSH target invalidates it.
- `usage` and `sampled_at` describe the most recent sample. Readings are absent before the first check (`device_status_pending`), after a failed check, when paused or disconnected, or when the last result is at least two minutes old (`device_status_stale`). Percentages range from 0 to 100. `load_1` is the raw one-minute load average where available. An absent reading differs from zero. `reason` and `missing` give overall and field-level reason codes for unavailable data.
- `activity` counts running conversations and attached terminal windows separately. Only the owner gets `conversations` with IDs and known directories. Locked and temporary chats omit titles and paths. Queries fetch all matches in batches of 200 conversation IDs to bound SQL parameters on both supported databases.

`TerminalAction` takes a conversation ID, a viewer `actor` and an `actionJson` string using the [shared terminal operations](../code/terminals.md#clients-and-recovery). Use `{"op":"rename","window":1,"name":"build"}` to change a window name. An empty name restores the localized label. A duplicate name returns `AlreadyExists` and a missing window returns `NotFound`.

`ListDevices.terminals` identifies each window by its terminal ID, host scheme, device ID or SSH alias, window number and last reported status. An unlocked chat also supplies its title and window name to the owner. `AdminListDevices` omits names and chat titles. To stop a window, pass `id` to `CloseHostedTerminal` or `account_id` and `id` to `AdminCloseHostedTerminal`. For interactive access, `TerminalAction` takes a conversation `id`, a stable viewer `actor` and `action_json` using the [terminal operations](../code/terminals.md#clients-and-recovery). Parse `result_json` as the operation result.

Use `op=close` with `ifIdle=true` to check the foreground program. A `busy` response needs confirmation. Submit a confirmed close with a new request ID and the original terminal ID. If the host is unreachable or its reply was lost, `pendingClose=true` in the result JSON or `pending_close=true` in a hosted close response means Cloud removed the window and queued shutdown in the same transaction. `ListDevices` reports `status=closing` for detached requests. Archiving or deleting a chat detaches all its windows and deletes its checkpoint.

Cloud checks pending requests at startup and every 15 seconds. Retrying through a hosted close RPC sends only a close for that terminal ID. SSH retries require the original host fingerprint and login. Requests whose original target cannot be verified remain pending. `RemovePendingTerminalClose(id)` and `AdminRemovePendingTerminalClose(account_id, id)` forget a detached request and stop future retries. Repeating removal succeeds. An attached window cannot be removed this way. A close already sent may still take effect.

To add a host, set `create_only` to true in `PutDevice` or `AdminPutDevice`. An empty `device.key_id` on creation selects the account's first key or creates one in the same transaction if the account has none. Read the list again to get the assigned key ID and public key. An unavailable key or jump host returns `device_key_required` or `device_jump_unavailable`. Deleting a key or jump host that another connection uses returns `device_key_in_use` or `device_jump_in_use`.

## Clara Code sign-in

[Clara Code](../device-agent/README.md) uses desktop protocol version 2. Upgrade Cloud and Code together for device authorization. Both sign-in methods use the same Cloud account, session verification and logout.

**Device code**

1. Send an empty `POST /api/desktop/device/code`. The [response](../../pkg/appwire/device_grant.go) contains `device_code` for polling, `user_code` for display, `verification_uri` for manual input, `verification_uri_complete` with the code filled in, `expires_in` and `interval`. The last two values are in seconds. Cloud uses the desktop authorization lifetime of 300 seconds per attempt and requests five seconds between polls.
2. Open either verification URL in a browser. After sign-in, the user checks or enters the eight-character code and approves or denies access. The WebUI sends `POST /api/desktop/device/authorize` with the browser session and a JSON body such as `{"user_code":"ABCD-EFGH","approve":true}`. Use `false` to deny. A decision returns HTTP 204. For `mfa_reauth_required`, verify the session and retry the same decision.
3. After each interval, send `POST /api/desktop/token` with JSON fields `device_code`, `device_id`, `platform` and `device_name`. The first successful exchange consumes the grant. HTTP 400 includes a JSON `error` and the same `Clara-Error-Code`. Continue on `authorization_pending`. Stop on `access_denied` or `expired_token`, which also covers spent and invalid codes.
4. Code follows the [device polling rules](https://www.rfc-editor.org/rfc/rfc8628.html#section-3.5). It adds five seconds to the interval for the rest of the attempt on `slow_down` and doubles the next delay after a transport failure or temporary server error. Cancellation, code expiry or the [Code login timeout](../code/configuration.md#account-device-and-session-timeouts) ends polling. Code never opens a loopback callback for terminal device-code login.

**Browser callback**

Check `GET /api/desktop/status`. The signed-in browser approves the loopback redirect URI and PKCE challenge through `POST /api/desktop/authorize`. Send `code`, `code_verifier`, `redirect_uri`, `device_id`, `platform` and `device_name` to `POST /api/desktop/token`. The browser must be able to reach the Code process at the redirect URI.

**Shared session**

Save `account_id` and use `token` from the successful exchange as the bearer credential for the endpoints below. Browser sessions and the public gateway use separate credentials. Find the login under **Settings → Security → Active sessions** even for model-only use. Reauthorizing the same account and installation replaces the session. Replacement, revocation or `POST /api/desktop/logout` invalidates the old credential and closes its device connection.

### Tool discovery and execution

`GET /api/desktop/tools` returns the [account tool catalog](../../pkg/appwire/channels.go) with web and MCP schemas, media capabilities, voice aliases and OCR batch settings. It uses the desktop login and works independently of the selected model or a device connection.

`POST /api/desktop/tools` accepts a tool `name`, JSON `input` and, for MCP, the opaque `binding` from discovery. Code also sends `Clara-Tool-Name` and, when present, `Clara-Tool-Binding` so Cloud can select the execution deadline before receiving the body. These values must match the JSON. Older clients can omit the headers. When media input is required, Code sends the selected `file` as base64 and only its basename in the input. Results carry `output`, optional `script_value` and, for generated media, the new `file` bytes. Code writes those bytes locally. Every call rechecks Cloud permissions and uses normal channel billing. A changed MCP binding requires fresh discovery. The endpoint provides only channel operations. [Local selection rules](../code/channels.md) apply before execution.

### Models

`GET /api/desktop/models` returns the [catalog](../../pkg/appwire/cloud.go) available to this account in the WebUI. The first available alias is `default_alias`, or an empty string when `models` is empty. Each model exposes `alias`, `display_name`, `context_window`, `max_output_tokens`, `modalities` and `reasoning_levels` (each with `level` and `display_name`). The two token counts use zero for an unspecified limit. The `compaction` object supplies the effective `reserve_tokens`, `background_tokens` and `keep_recent_tokens` for each model. Explicit [Code settings](../code/configuration.md#context-window-and-compaction) override these values locally. Channel credentials, upstream model IDs and routing configuration stay on the server.

Each model's `limits` object provides the effective `model_request_bytes`, source `image_bytes` and `image_pixels`, per-request `input_images`, and per-image `image_output_pixels` and `image_edge` in pixels. Code uses these values to prepare attachments and check the active history.

The optional fields `all_requests_prompt` and `agent_prompt` carry the managed model's [additional prompts](configuration.md#model-prompts). Clara Code applies them from the current catalog before calling `/api/desktop/responses`. The desktop relay forwards those instructions without adding a second copy.

The optional catalog flag `replay_reasoning: true` tells Code to include the original reasoning in tool continuations for DeepSeek aliases. Send a `reasoning` item before the tool call with `content` parts of type `reasoning_text`. Keep the item ID and encrypted reference when available.

`POST /api/desktop/responses` accepts a Responses request with the alias in `model`. Omit `reasoning.effort` for the default behavior. An explicit effort, including `none`, must match an advertised level. Each request checks the current in-app permissions, subscription, input modalities and effort. The Cloud relay handles upstream selection, Responses or Chat Completions conversion, output token limits, credit checks, billing and request logging. Set `stream` to `true` for server-sent events. A disconnected stream may contain partial output. The relay does not replay a request after committing output. In `--demo` mode the `demo` alias returns a deterministic reply without contacting an upstream.

The relay buffers JSON to validate and convert each request. The system setting `model_request_bytes` applies at ingress and to the serialized upstream request, including expanded history, provider parameters, tool results and base64 images. A body at the limit is accepted at that stage. An oversized body fails with HTTP 413 and `request_too_large` without truncation.

| HTTP status and `Clara-Error-Code` | Meaning |
| --- | --- |
| 401 `login_required` | Sign in again. Upstream authentication errors leave the desktop session valid. |
| 404 `model_not_found` | The alias is unavailable to this account. |
| 400 `unsupported_reasoning_effort` or `unsupported_modality` | Choose advertised capabilities. |
| 400 `missing_reasoning` | The upstream requires the reasoning for a previous tool call. Retry the model request with its saved reasoning and tool results. |
| 402 `insufficient_credit` | Quota and balance are exhausted. |

### Desktop connections

The [device connector](../device-agent/README.md) opens `GET /api/desktop/connect?version=2` whether started with `clara-code device` or by double-clicking `clara-code.exe` in Windows File Explorer. Forward WebSocket upgrades to the process running the agents. Keep connections open between 25-second heartbeats. Stopping the connector or pausing the device leaves model access active.

The [device protocol](../../pkg/appwire/desktop.go) starts with the device home and shell, followed by Cloud's enabled state. Cloud sends requests with connection-local IDs for file operations and commands. Reads use byte ranges. Writes use chunks with the same ID until the final chunk. State changes and cancellation travel on the same connection. Cloud also uses the command channel for on-demand device status reads.

The [desktop transport](../../pkg/appwire/desktop) splits in-memory data and streamed uploads into frames of at most 1 MiB. This is a per-frame payload size. A streamed upload ends only on clean EOF, with an empty final frame if the last read filled the buffer before EOF. Cancellation or a paused connection discards pending terminal fragments and interrupts open writes. Directory replies use entry offsets and a final count, so a missing batch fails the listing.

Commands require `output_chunks: true` in both the connector hello and each `exec` request. Cloud checks the hello before dispatch. The connector checks the request before starting a process. A missing flag returns `unsupported` with an upgrade instruction and leaves file operations and login intact.

Each command output frame carries `more: true`, nonempty `data` and the starting byte `offset`. The final status frame has no data and gives the total byte count in `offset`. An omitted offset means zero. Reassemble bytes before decoding text because frames can split a Unicode character. Preserve partial output if the stream fails. A disconnect without a final acknowledgement leaves the execution outcome unknown. Do not replay the command.

The WebUI uses its browser session for `ListDevices`. Online and enabled are separate. Use the installation ID for `SetDesktopDeviceEnabled` and `RenameDesktopDevice` (`id` and `name` of 1–80 characters). An account's chosen name survives reconnection and reauthorization, and `device://` paths remain valid. Use the session ID with `RevokeSession`. Administrators have `AdminRenameDesktopDevice`, `AdminSetDesktopDeviceEnabled` and `AdminRevokeDesktopDevice` with the target account.
