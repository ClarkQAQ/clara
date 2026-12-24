# Cloud HTTP and Connect APIs

After starting the service, open [RapiDoc](http://127.0.0.1:8080/api/rpc/swagger/) to inspect the [Swagger JSON](http://127.0.0.1:8080/api/rpc/swagger/api.json) and try unary Connect RPCs. Call `Login` for a session token, then enter the full `Bearer <session-token>` value in the authorization field. Administrative APIs require an administrator session. Each account has one model relay API key. Copy the key and the base URL (`<origin>/api/v1`) from **Settings → Security**. You can also retrieve the key with `GetAPIKey`. By default, `GetAPIKey` replaces a digest-only key and returns the new key. Set `readOnly` to `true` to preserve the existing key and receive only its metadata when the token is unavailable.

Open [docs/api.http](../api.http) in an editor that supports HTTP request files. Enter a local test account's email and password, run `Login`, and copy the returned `token` into `@token`. Use `GetAuthMethods` to verify anonymous access and `GetAccount` to verify the session. Use a Connect client for streaming methods. Each method documents its cursors and response events.

Connect errors carry standard status codes and can include a `cloud.v1.ErrorDetail` with a stable reason and public parameters. Browser-facing HTTP errors can carry the stable reason in the `Clara-Error-Code` header. Use these identifiers for handling and localization. English error summaries are intended for diagnostics.

RPC contracts live in `proto/cloud/v1/`. Install Buf with `(cd web && bun install --frozen-lockfile)`. Both generators lint the [Buf module](../../buf.yaml) before running local plugins.

- `go generate ./cmd/clara-cloud` uses [buf.gen.yaml](../../buf.gen.yaml) and the plugins pinned in `go.mod` to generate Go Protobuf and Connect code, Swagger JSON and `docs/api.http`.
- `(cd web && bun run generate:rpc)` uses [web/buf.gen.yaml](../../web/buf.gen.yaml) to generate TypeScript. The frontend `dev` and `build` commands run this step first.
- `go generate ./...` runs both generators and builds the web assets embedded in the Go binary.

## Account names

`Account.displayName` contains only the name the user saved. Send an empty `displayName` to `UpdateAccountName` to resume using the default. `Account.effectiveDisplayName` returns the saved name or the current [default name](usage.md). Use this value for display and the stable account ID for identity and permissions.

`StorageMember.name` and `StorageShare.ownerName` use effective names. The public invitation preview only includes a name the owner explicitly set.

## Chat file location

`GetPreferences` returns `chatFolderId`, the current library path in `chatFolderPath`, and an independent `chatFolderVersion`. The default path is `/对话文件`. The ID can be empty until the first use. A move or rename changes the displayed path while preserving the selected ID.

Call `UpdateChatFolder` with `{"folderId":"<folder-id>","version":"0"}` using the version you read. Use an owned library folder ID, `"root"` for the library root, or an empty ID to restore the default. The response contains updated `preferences`. Saving or deleting the selected folder increments the version. An invalid target returns `INVALID_ARGUMENT` with `preferences_invalid`. On `ABORTED` with `preferences_conflict`, read the latest preferences before retrying.

## Account language and home greetings

Read `preferences.locale` and `preferences.localeVersion` with `GetPreferences`. An empty locale means the account has no saved language. The WebUI initializes it from the selection on the sign-in page or the first supported browser language, with Simplified Chinese as the fallback. A saved account language takes precedence on every device.

Call `UpdateLocale` with the language and the version you read. For example, send `{"locale":"en","version":"0"}` for a new account. Use `en` for English, `zh-CN` for Simplified Chinese, or an empty string to clear the preference. The response contains the updated `preferences`. Each successful write increments only `localeVersion`. A stale version returns `ABORTED` with `preferences_conflict`. Fetch the latest preferences before retrying. An unsupported language returns `INVALID_ARGUMENT` with `preferences_invalid`.

`GetHomeGreetings` returns the account’s `greetings` in file order. When `usesDefaults` is true, the client can display the localized built-in greeting at the selected index. Otherwise, display the returned line as written, even if it matches one of the defaults. See [language and greeting storage](storage.md#account-language-and-home-greetings).

## Messages, search and pages

`GetTimeline` and `GetClaraTimeline` include model and reasoning changes in `process` on the page containing the new user message. The server compares the selections saved with consecutive user messages. Queued inputs produce changes when they enter the timeline. Updating conversation preferences alone emits no change. The event streams deliver the same `model.selection` events with an empty `turn_id`. Place each `model_change` after `after_message_sequence` (zero means before the first message), preserving event sequence order at the same position. At the branch boundary, place `inherited` changes above the branch divider and local changes below it. Compare `previous` and `current` using the model alias and the runtime mode or, when empty, the reasoning effort.

Use `GetClientLimits` for the current account-facing limits. `message_bytes` and `answer_bytes` count UTF-8 bytes after decoding. For plain text in `SendMessage` and `SendClaraMessage`, omit `draft` when it matches `text`. With inline references, send `composer_content` alone. Legacy clients can still include both fields. Message size checks exclude serialized field names, JSON escaping, attachment paths and generated skill instructions. Preserve the same `request_id` when retrying.

For the sidebar, call `SearchMessages` with `group_by_conversation=true` and pass `next_cursor` as `cursor` until it is empty. Ungrouped calls return up to 50 messages per page in descending message order. Follow the same cursor pattern for these and for `ListFiles` searches, including the default 500-file search page. `search_bytes` applies to the query. Page search returns each matching ID once across direct and inherited grants.

Use `CreateConversation` with `meta.context.kind` set to `knowledge` and `meta.context.pageId` set to the page ID for a page chat. Multiple conversations may reference the same page. A conversation plan is created by a plan proposal. Reading a chat never reconstructs a plan from message text.

Use `SetMessageFeedback.feedback` to select positive or negative feedback, or send `MESSAGE_FEEDBACK_UNSPECIFIED` to clear the rating. For personal Agent activity, `ListAgentTicks` returns the run summary and a list of deliveries linked by turn ID.

Pages, memories and skill manifests use the text file limit for the complete document, including frontmatter. See [collaborative library documents](collaboration.md) for the editing protocol, retries, presence, permissions and file-level conflicts.

For an HTTP automation inbox, `inbox_bytes` applies to the full JSON body. A larger request returns HTTP 413. For `AddAutomationMessage` it applies to the combined UTF-8 length of the subject, topic and body. `temporary_ttl` and `tick_retention` are durations in milliseconds.

### Library transfers

For `POST /api/transfers/downloads` with `purpose: "read"`, targets `instructions` (conversation Agent) and `resident_instructions` (personal Agent) include the new-account template in `defaultText`. The download URL and revision refer to the saved file. To restore the template, upload it with the saved file's revision.

Pass the opaque `next_page_token` from `ListTrash` back as `page_token` to continue even if the previous page’s last entry was restored or purged.

`PagesService` takes a parent folder ID on creation and a stable page ID for later operations. `WatchPage` streams changes and the caller's effective role in presence frames. Pages, memories and skill directories use the same grants as ordinary files and folders.

Use `/api/library/archives` with an authenticated session. A job ID belongs to its requesting account.

| Method | Query | Operation |
| --- | --- | --- |
| POST | None | Send `operation`, `name` and either `ids` for `export` or `target` and byte `size` for `import` or `skill`. Use `root` for the library root. |
| POST | None | Send `{"operation":"extract","ids":["<entry-id>"]}` to queue extraction of one stored `.zip` file. The server derives the name, size and target from the entry. |
| POST | `id`, `action=part` | Request the next part size and any presigned PUT URL. |
| PUT | `id`, `offset` | Stream a relay part at the confirmed byte offset. For a direct upload send `action=confirm` and `etag` after the storage service accepts the part. |
| GET | `id` or `cursor` | Read one job or list recent jobs. The last displayed ID continues a list. |
| GET | `id`, `action=conflicts`, `cursor` | Read conflicting paths. The last displayed path continues the list. |
| POST | `id`, `action` | Apply `skip`, `overwrite` or `rename` to all conflicts, `cancel` an unfinished job, `retry` a failed job, or request `download` after export. |
| POST | `action=clear` | Hide all `done`, `failed` and `cancelled` jobs from the caller’s list across all pages. Returns the number newly hidden. Cached downloads keep their original expiry. Retrying a failed job by ID makes it visible again. |

List requests return up to 50 rows and one lookahead row. A job moves through `uploading` for imports, `queued`, `running`, optionally `waiting` and finally `done`, `failed` or `cancelled`. Check the job after an interrupted response. Import publication and completion commit together. The final direct upload confirmation queues multipart completion. The worker checks the remote object before resuming an interrupted completion.

`GET /api/library/entry?id=<entry-id>&actions=1` includes `canExtract` for supported archives in writable directories. Extraction skips uploading and creates a new sibling folder, adding a number if needed. A grant on the file alone does not grant access to its parent.

`GET /api/library/entries?category=folders` lists visible folders, including shared folders, across the library. Supply `parentId` to list direct subfolders. Search, sort and cursor parameters apply to the filtered set. Skills and their internal directories are excluded.

## Payments

For administrator requests, `ListBillingOrders` and `ListBalanceEntries` return an `accountReference` with the current label on each row. The original `accountId` remains available for filters and details. Personal lists omit the reference.

Administrators use `ListPaymentApplications` and `PutPaymentApplication`. Supply the current revision when editing. Omit unchanged keys. The response includes the configured state and the list response includes the notification URL.

Use `PreviewBillingOrder.methods` to select a payment provider for this quote. A nonempty `unavailableReason` explains why a method cannot be used. For zero due, omit the provider. Retry `CreateBillingOrder` with the same purchase, provider and idempotency key. Navigate to `redirectUrl` when present. Pass the original order ID to `ManageBillingPayment` with action `refresh`, `continue` or `cancel`. Read `order.state` and `order.refundState` separately. The payment status on a browser return has no authority to grant credit.

Alipay sends a form POST to `/api/payments/alipay_vibe_pay/notify`. Forward it without a login redirect or body rewriting. Cloud verifies the signed fields and acknowledges accepted notifications with HTTP 200 and the exact body `success`. See [payment setup and recovery](payments.md).

## Tool channels

Use `ListToolChannels`, `PutToolChannel`, and `DeleteToolChannel` with an administrator session. Omit the ID on create. For updates and deletion, supply the ID and current revision. Omit `secret` on update to retain the saved key. The response reports only `hasSecret`. Each instance has its own `enabled` flag.

Send the full catalog through `UpdateBillingCatalog` with tiers nested under `plans[].tiers`. Select each tool channel by ID or disable it on that tier. The public catalog and account overviews report effective availability. Tool requests have a separate `kind` and `quantity` in usage records. See [tool pricing](configuration.md#tool-channels) for the units.

For audio.cpp, set `provider` to `audiocpp`, `kind` to `asr` or `speech`, and `model` to one registered ID. The admin RPC `DiscoverAudioModels` accepts `endpoint` and `kind`. Pass `model` for speech to also fetch `builtinVoices` and `voices`. A `warning` identifies a failed source when the other is available. In `voice.voices[]` set `alias`, `id` and `builtin`. A preset with an empty ID uses the server default. Set `voice.sampleRate` and `voice.channels` together or omit both. See [channel configuration](configuration.md#audiocpp).

`RecognizeSpeech` accepts one complete recording in `audio` and returns `text` and `durationMs`. The account needs an active `asr` channel. Use binary Connect for the WebUI or base64 for the JSON representation of the bytes. Use `GetClientLimits` to size each recording by `asr_bytes` and `asr_seconds` (32 MiB and 600 seconds by default). Include encoding overhead when configuring a reverse proxy. The server splits each recording as required by the channel and combines the transcript and duration in order. The RPC creates no conversation or attachment.

### Live dictation

When `GetClientLimits.liveDictation` is true, open a same-origin WebSocket at `/api/asr/live`. Send `{"token":"<session token>"}` as the first text frame. Cloud resolves the account's current recognition channel and checks model capability.

1. On `ready`, send binary frames of mono 16 kHz signed little-endian PCM16 with complete samples. Retain audio until `accepted`. On `offline` or a failed handshake before sending audio, use `RecognizeSpeech` with WAV segments when recording stops.
2. Updates are JSON objects with a `type`. Within a segment, `partial.text` replaces the provisional display, `delta.text` appends to committed deltas, and `done.text` replaces the entire segment. Missing text means an empty string. Keep completed segments across subsequent `accepted` events.
3. Send the text frame `stop` to flush the last segment. Wait for `finish` before using the final transcript. Close the socket to cancel. An `error` frame includes a `reason` code. After an interruption keep only completed segments and avoid replaying submitted audio.

Forward WebSocket upgrades to Cloud. Between Cloud and audio.cpp, allow full-duplex HTTP/1.1 chunked uploads and disable request and response buffering for [live transcription](https://github.com/0xShug0/audio.cpp/blob/main/app/server/api.md#post-v1audiotranscriptionslive). Speech playback uses `StreamMessageSpeech` with mono PCM16 at the returned sample rate.

## Reverse proxies and the WebUI

In development, Vite proxies `/api` requests to `CLARA_DEV_BACKEND`, which defaults to `http://127.0.0.1:8080`. In production, configure the reverse proxy to forward the `/api` path and the browser's original `Host`, including its port, to the Go service. Enable WebSocket upgrades for the model relay. If the proxy terminates HTTPS, configure it to overwrite `X-Forwarded-Proto` with the external request scheme and restrict Go service access to traffic from the proxy.

Page routes are declared in [`web/app-routes.json`](../../web/app-routes.json). Frontend navigation, Vite development and preview, and the Go service share this route table.

Forward `GET` and `HEAD` requests for [`/.well-known/change-password`](https://www.w3.org/TR/change-password-url/) at the origin root to Clara. It returns a `307` redirect to `/settings/security/password`, which opens the password dialog after sign-in. Keep unknown `/.well-known/` paths returning `404` so password managers can detect support.

File and directory IDs use the `libfile_` prefix. Use the ID returned by the library or workspace APIs in entry selectors, transfers, and file URLs such as `/spaces?file=libfile_01h2xcejqtf2nbrexx3vqjhp41`.

`GET /api/library/entries` accepts `sort=modified` (newest changes first, the default) or `sort=natural` (ascending display name with numeric ordering). Keep the same sort and filters when passing `nextCursor` as `cursor`. Use `view=favorites` to list saved items. Each page contains up to 50 entries. Follow the cursor until it is empty. Entries can include `title` and `description` from the stored OKF header. Images include an opaque `imageRevision` for preview reuse.

Both `/api/library/entries` and `/api/library/entry` return `creatorId` and `creatorName` alongside `ownerId` and `ownerName`. Both names use the account's effective display name. For entries predating creator tracking, both creator fields are empty and clients display `ownerName`. A nonempty `creatorId` with an empty `creatorName` indicates an unresolved creator. Ownership filters and permissions still use the owner.

A folder's optional `sharing` field is `outgoing` for the owner when the folder has a joined member or an active invitation link, and `incoming` for a direct recipient. Folders with inherited access alone omit this field. Use `role` and `shareId` for effective access.

Image results in `/api/library/entries`, `/api/library/entry`, grid covers, trash previews and `POST /api/transfers/downloads` with `purpose: "preview"` can include `blurhash`, `imageWidth` and `imageHeight`. The dimensions in pixels account for EXIF orientation. Use them to fit the placeholder until the image loads. All three fields are omitted when there is no stored hash. Preview grants exclude EXIF fields.

The authenticated grid uses two [preview endpoints](storage.md#library-grid-previews). Neither changes the file download flow.

| Request | Result |
| --- | --- |
| `POST /api/library/grid-previews` with JSON arrays `ids` (library folder IDs) and/or `trashIds` (IDs from `ListTrash`) | A JSON object keyed by the supplied IDs. Missing or inaccessible items are omitted. A preview contains `id`, `kind`, `name` and optional `title`, `description`, `imageRevision` and `cover`. A folder's `cover` contains up to three immediate image or OKF previews. |
| `GET /api/library/thumbnail?id=…` | A still image with the response MIME type and a longest edge of at most 512 pixels. For a deleted file or a deleted folder's cover, use the preview's file `id` and include the enclosing `trashId`. |

Preview responses use `Cache-Control: private, no-store`. A missing image or expired snapshot returns HTTP 404. Invalid image data returns HTTP 400. A source over the configured image byte limit returns HTTP 413. Clients can keep the file icon on failure.

The production web build supports installation over HTTPS and on localhost. Serve `/manifest.webmanifest` and `/service-worker.js` from the same origin as the app, with the app shell and assets from the same build. The app checks connectivity through `/api/health`. Users can manage updates under **Settings → App**.

Conversation speech playback uses a Connect RPC server stream. When the first frame sets `wait_for_completion`, clients buffer the PCM audio and play it only after the stream ends successfully. Reverse proxies should forward each chunk from `/api/rpc/cloud.v1.CloudService/StreamMessageSpeech` and propagate client disconnects. For NGINX, disable buffering on this endpoint with `proxy_buffering off`.

## Runtime limits

`GetRuntimeSettings` returns `limit_overrides`, `default_limits` and `effective_limits`. The defaults are resolved without per-feature overrides. The effective map includes inheritance from the current command timeout. See [keys, units and scope](limits.md). Send `UpdateRuntimeSettings` with the current revision and `patch.limit_overrides`. An absent key preserves the stored value, zero clears it and a positive integer sets it. Unknown keys and negative values reject the transaction. Older backups that lack the override map preserve the destination overrides. A present empty map restores inheritance.

Authenticated clients can call `GetClientLimits` to obtain the subset needed by the UI. Client retention durations use milliseconds. File-size errors return HTTP 413 with `Clara-Error-Code: file_size_limit`, `Clara-File-Kind` and `Clara-File-Limit` in bytes. An optional `kindHint` on upload preparation can improve the rejection message. Only the content determines the final type.

## Connection management

`RuntimeAccountSettings.ssh_enabled` controls deployment-wide SSH access. Omit the field in a runtime settings update to preserve its current value. When disabled, `ListDevices` returns only desktop devices and the flag. Account SSH operations and all connection probes return the reason `ssh_disabled`.

Administrators use `AdminListDevices` with `account_id` to read saved configuration and desktop state without generating a key. The `Admin` variants of the SSH key and connection methods accept the same fields as the account methods plus `account_id`. Configuration remains editable while SSH is off.

To add a host, set `create_only` to true in `PutDevice` or `AdminPutDevice`. An empty `device.key_id` on creation selects the account's first key or creates one in the same transaction if the account has none. Read the list again to get the assigned key ID and public key. An unavailable key or jump host returns `device_key_required` or `device_jump_unavailable`. Deleting a key or jump host that another connection uses returns `device_key_in_use` or `device_jump_in_use`.

Use `AdminSetDesktopDeviceEnabled` with the installation ID to pause or resume access and `AdminRevokeDesktopDevice` with the session ID to end a desktop authorization.

## Clara Code sign-in

[Clara Code](../device-agent/README.md) checks protocol version 2 at `GET /api/desktop/status`. The authenticated browser approves a loopback redirect URI and PKCE challenge at `POST /api/desktop/authorize`. The client posts the resulting code, verifier, redirect URI, installation ID, platform and device name to `POST /api/desktop/token`. The response contains `account_id` and `token`. Use this token as a bearer credential for the model and device endpoints below. Browser RPCs and the public `/api/v1` model gateway keep their own authentication.

All sign-ins appear in **Settings → Security → Active sessions**, including those used only for models. Reauthorizing the same installation on the same account replaces the previous session. Replacement, session revocation and `POST /api/desktop/logout` invalidate the old token for model requests and close its device connection.

### Models

`GET /api/desktop/models` returns the [catalog](../../pkg/appwire/cloud.go) available to this account in the WebUI. The first available alias is `default_alias`, or an empty string when `models` is empty. Each model exposes `alias`, `display_name`, `context_window`, `max_output_tokens`, `modalities` and `reasoning_levels` (each with `level` and `display_name`). The two token counts use zero for an unspecified limit. Channel credentials, upstream model IDs and routing configuration stay on the server.

`POST /api/desktop/responses` accepts a Responses request with the alias in `model`. Omit `reasoning.effort` for the default behavior. An explicit effort, including `none`, must match an advertised level. Each request checks the current in-app permissions, subscription, input modalities and effort. The Cloud relay handles upstream selection, Responses or Chat Completions conversion, output token limits, credit checks, billing and request logging. Set `stream` to `true` for server-sent events. A disconnected stream may contain partial output. The relay does not replay a request after committing output. In `--demo` mode the `demo` alias returns a deterministic reply without contacting an upstream.

The relay buffers JSON to validate and convert each request. Its existing 32 MiB (33,554,432 bytes) per-body limit applies at ingress and to the serialized request entering upstream processing, including expanded or converted input. A body at the limit is accepted at that stage. An oversized body fails with HTTP 413 and `request_too_large` without truncation.

Check the `Clara-Error-Code` header. Only HTTP 401 with `login_required` signals an invalid sign-in. Upstream authentication failures leave the session valid. HTTP 404 with `model_not_found` means the alias is unavailable to this account. HTTP 400 with `unsupported_reasoning_effort` or `unsupported_modality` indicates an incompatible selection or input. HTTP 402 with `insufficient_credit` signals exhausted quota and balance.

### Desktop connections

Only `clara-code device` opens `GET /api/desktop/connect?version=2`. Cloud identifies the installation from the session. Forward WebSocket upgrades to the Cloud process running the Agents. Keep the connection open between heartbeats, which run every 25 seconds. Pausing device access or stopping the connector leaves model access available.

The [device protocol](../../pkg/appwire/desktop.go) starts with the device home and shell, followed by Cloud's enabled state. Cloud sends requests with connection-local IDs for file operations and commands. Reads use byte ranges. Writes use chunks with the same ID until the final chunk. State changes and cancellation travel on the same connection. Only the Cloud Agent dispatches tool requests.

The WebUI uses the browser session for `ListDevices`, `RenameDesktopDevice`, `SetDesktopDeviceEnabled` and `RevokeSession`. The desktop list reports online and enabled states separately. The installation ID identifies a tool target and its enabled setting. The session ID identifies the authorization to revoke.

Send the installation `id` and a `name` of 1 to 80 characters to `RenameDesktopDevice`. Administrators use `AdminRenameDesktopDevice` with the additional `account_id` field. The display name applies to that installation on that account, including after reconnection or reauthorization. Existing `device://` paths stay valid.
