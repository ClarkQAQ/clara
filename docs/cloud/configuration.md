# Administer Clara Cloud

Start with [deployment and your first model](README.md). Use the account menu to open **Administration**. The navigation groups account access, model routing, billing and system settings.

| I want to… | Where to change it |
| --- | --- |
| Choose a port, database, currency or storage backend | [Startup settings](#startup-settings) |
| Control registration, SSH and agent schedules | [Runtime settings](#runtime-settings) |
| Connect a provider or change failover | [Model channels and managed models](#model-gateway-and-billing) |
| Authorize a Codex subscription | [Codex OAuth channels](#codex-oauth-channels) |
| Grant access to files, personal agents and automations | [Subscriptions and balances](#subscriptions-and-balances) |
| Add web search, image generation, transcription, OCR or MCP | [Tool channels](#tool-channels) |
| Diagnose missing results or rejected uploads | [Processing limits](limits.md) · [Request logs](#request-and-audit-logs) |

## Startup settings

The server reads process variables and a `.env` in its working directory. See [the generated variable reference](../../.env.example) for every name and unit. Restart the service to pick up changes.

| Variable | Use |
| --- | --- |
| `LISTEN` | HTTP address. A local binary uses `127.0.0.1:8080`. The container listens on `0.0.0.0:8080` internally. |
| `DATA_ROOT` | Persistent directory for SQLite, local objects, locks and temporary archive work. The Compose example uses `/data`. |
| `DATABASE_URL` | Leave unset for SQLite or provide a dedicated PostgreSQL connection URL. |
| `WEB_SESSION_KEY`, `SECRETS_CONFIG_KEY` | Generate once with `clara-cloud keygen` and keep with your [installation backup](upgrades.md#back-up-the-installation). |
| `BILLING_CURRENCY` | Set a three-letter currency explicitly. The first database initialization fixes it for that installation. |
| `WEB_ROOT` | Override the bundled web app with a directory. |

With [Compose](../../compose.yaml), `CLARA_PORT` and `BILLING_CURRENCY` come from the host shell or the adjacent `.env`. Add other server variables under `services.cloud.environment` and run `docker compose up -d` to recreate the service with the updated configuration.

## Runtime settings

Use **System → Runtime settings** to change registration, concurrency, general file size and trash retention. Existing trash items keep their recorded expiry. **System → Processing limits** sets file-type and operation overrides. [Follow the effective value](limits.md#defaults-and-scope) when diagnosing a limit.

### Connect accounts to machines

SSH starts disabled. Enable **SSH connections** under **Account** to let users manage hosts and keys. Disabling SSH disconnects active commands, SFTP transfers, probes and jump hosts. Already detached remote processes may continue. [Clara Code device connections](../device-agent/README.md) work independently.

Open **Manage accounts → Manage connections** on an account. Changes also appear in that user's **Settings → Devices**.

- **SSH connections** manages host details and tests. Saving the first host creates a key if needed. Copy the public key from the host. Update dependent hosts before removing a jump host.
- **SSH keys** manages named keys and their public values. Only unused keys can be deleted.
- **Local devices** lets you rename a computer or pause file and command access while keeping the login usable for models. Revoke the login under **Active sessions** to end both.

Administrators can edit stored hosts when SSH is disabled. Tests require SSH and an active account. Re-enabling SSH restores access to enabled hosts.

Cloud checks enabled SSH hosts on active accounts in the background. Each check uses the saved key and jump hosts. The first connection can record a host fingerprint even if nobody opens the device list. The first sample identifies the operating system before running the system queries. An SFTP-only login can be reachable while denying shell commands. **Test SFTP connection** keeps a separate result. The last successful contact includes both types of check.

Hover over a host to [inspect its saved status](../device-agent/README.md#inspect-device-status). Administrators viewing another account see activity counts without conversation titles or working directories.

### Schedule background checks

In **Agent**, configure personal agent heartbeats. They start enabled every two hours, with a minimum interval of 1 ms. Shortening the interval can move a scheduled check earlier. Lengthening it applies after the next completed check.

Turning heartbeats off suspends new scheduled and follow-triggered checks. Active work finishes. Chat, automations and follow management remain available. Re-enabling combines overdue checks and pending follows in one run per agent.

## Model gateway and billing

### Route a request

A **channel** holds an upstream URL, protocols, credentials and available model IDs. A **managed model** is a user-facing API ID backed by an ordered list of candidates. Each candidate connects that ID to a channel, an upstream ID and either a particular credential or **All enabled credentials**.

1. Under **Model channels**, choose **New model channel**. For **API key**, enter the provider's endpoint and select Responses, Chat Completions or both. Add model IDs manually or select them after **Fetch models**. For **Codex subscription**, [authorize the account](#codex-oauth-channels). The channel type is fixed on creation.
2. On channels with both protocols, leave a model on the channel defaults or pin its outbound protocol. Refreshing the catalog preserves these choices. Older configurations use the channel defaults.
3. Under **Manage models**, add and order candidates. **Automatic failover** walks them in order from the active selection. **Manual selection** tries credentials only on the selected candidate. Enable **Available in the app**, **Available via API** or both.
4. Test in chat and inspect **Request logs**. The gateway passes through matching protocols and converts others with [the relay](../../pkg/model/relay). Responses supports compaction and WebSockets. Cached continuation state belongs to the account. Resend context if the cache is lost.

For DeepSeek aliases and upstream model IDs, Cloud and connected Code clients replay the saved reasoning alongside tool calls. The relay maps inline Responses `reasoning_text` to Chat Completions `reasoning_content`. If a provider explicitly rejects missing reasoning before output starts, the gateway can try the next eligible route. If the final route reports the same error, the gateway returns `missing_reasoning` and forwards that route's retry timing headers.

Removing a channel removes all of its candidates. Removing a model ID or credential removes candidates tied to that ID or explicit credential. Candidates using **All enabled credentials** survive a single credential removal. If the selected candidate disappears, the first remaining one takes over. A model with none keeps its pricing and loses both access switches.

### Model prompts

In **Manage models**, open a model and expand **Additional prompts**. Both fields are optional and apply to everyone using that managed model, including connected Clara Code clients. Clear either field and save to remove it. Switching upstream candidates keeps the same prompts.

| Field | Where Clara uses it |
| --- | --- |
| **All requests** | Before the base instructions on every model call, including conversation titles, compaction summaries and [public API requests](api.md#model-gateway). |
| **Agent only** | After the Clara base instructions and before role, tool and mode rules in conversations, the personal Agent and subtasks. |

Clara sends both as developer instructions. Project `AGENTS.md` files keep their user role. Each subtask uses its own model. Switching models changes the instructions for the next request and preserves previous messages. Next-message suggestions reuse the completed turn's request, including both prompts.

Clara Code receives the prompts when it refreshes the Cloud model catalog. Users with access to a model can see its prompts in the local catalog. [Direct models](../code/configuration.md#model-prompts) use their own configuration, even when their names match a Cloud model.

### Codex OAuth channels

An administrator authorizes each upstream account for Cloud. Built-in agents and connected Clara Code clients use their Clara login. Public Responses and Chat Completions clients use the managed model ID and their Clara API key. Clara's access switches, subscription tiers, pricing, usage accounting and request logs still apply. The upstream Codex subscription is separate from a Clara billing plan.

1. In **New model channel**, set **Channel type** to **Codex subscription**. Cloud uses Responses at `https://chatgpt.com/backend-api/codex`.
2. Select **Authorize Codex account** and keep the dialog open while you sign in.
   - **Browser sign-in** uses OAuth with PKCE. Select **Authorize at OpenAI**. On the Cloud host, the browser can return to `http://localhost:1455/auth/callback`. If Cloud is remote, runs in a container or cannot bind the port, paste the full redirect URL or authorization code into Clara and confirm.
   - **Device code** shows a code. Open **Authorize at OpenAI**, enter the code and approve the request. Clara polls for completion.
3. Check the account ID, name the credential and repeat for any additional accounts. Each has its own enable switch.
4. Select IDs from **Built-in catalog** or enter IDs manually. The catalog ships with Cloud and reflects Pi's `openai-codex` list at `295ba95e`. It makes no upstream request and cannot verify account access. Save the channel, then [configure and test a managed model](#route-a-request).

Cloud uses the Pi 1.12.0 binary's client headers for Codex model requests, including WebSocket handshakes, HTTP fallback and compaction. The defaults are `Originator: pi` and `User-Agent: pi/1.12.0 (<platform>; bun/1.4.4; <arch>)`. Platform and architecture come from the Cloud host. Channel headers override either default. Browser authorization uses `originator=pi`. Device login, token exchange and refresh use `User-Agent: Bun/1.4.4`.

Cloud keeps each login draft in memory for the initiating administrator. The dialog receives the result on the [page event stream](api.md#page-events). Browser sign-in waits for a callback or a manually submitted code. If neither arrives within the five-minute login window, Cloud discards the draft and releases the local port.

Device codes follow the provider's expiry and polling interval. When the provider omits either value, Cloud uses the Codex default lifetime of 15 minutes or the RFC 8628 polling interval of 5 seconds. Each `slow_down` response adds 5 seconds to the interval. Start a new sign-in if the code expires.

Once the row shows **Authorized**, save the channel before the access token expires. A failed save can be retried while the draft is valid. Canceling the edit or restarting Cloud discards unsaved authorizations and leaves saved credentials unchanged.

On use, Cloud refreshes expired access tokens and retries once after an upstream 401. Within one Cloud process, concurrent requests for the same authorization share the refresh. If the refresh grant is invalid or the account ID changes during refresh, choose **Reauthorize** on the existing row and save to preserve candidate bindings. A Codex channel with no usable credentials is unavailable. See [Transfer Codex authorizations](upgrades.md#transfer-codex-authorizations) when moving deployments.

### Credentials and parameters

Users copy their relay URL and key from **Settings → Security**. An account has one relay key. A digest-only record shows its suffix. Rotating issues a copyable key and invalidates the old one immediately.

Cloud encrypts channel credentials, custom headers and JSON parameters with `SECRETS_CONFIG_KEY`. Opening a channel for editing retrieves API keys and headers in an audited administrator request. The editor shows Codex account IDs and authorization status without exposing OAuth tokens. On API key channels, custom headers override default authorization and also apply to catalog requests. On Codex channels, Cloud sets `Authorization` and `ChatGPT-Account-Id` from the selected credential. A model can set a display name and fixed reasoning effort. Request-level reasoning takes priority over channel parameters.

### Price a model

Rates use the ledger currency per million tokens. Name the base price and each recurring period. Select weekdays and optional time ranges in the model's time zone. A range includes its start and excludes its end. An earlier end time wraps into the next day. Periods cannot overlap. Other hours use the base price. Logs retain the price selected at request start and the final charge.

## Subscriptions and balances

### Give accounts access

Create a plan under **Billing → Subscriptions**. A plan groups tiers under a shared headline, description, notes, links, publication status and monthly or permanent term. Each tier has an ID, selector label, optional price, allowances and feature rights. A custom benefits list changes presentation only. Drag cards to reorder or use arrow keys, Home and End on the handle.

| Account state | Effective access |
| --- | --- |
| Active subscription | Its tier supplies rights and usage windows. |
| No active subscription, default tier selected | The default grants its features and allowances, including to existing accounts. Its term does not expire. |
| Neither | Ordinary models can draw on the account balance. No tier features or allowance are granted. |

Enable **Personal Agent and automations** to grant both features. Set storage, tool channels and model access separately. An empty **model** list permits all enabled models for that tier, including tier-only models. A populated list restricts access to those IDs. API and in-app switches still apply. Disabling storage leaves reading, downloading, shrinking and deleting available. Existing conversations and automation definitions remain.

Changing the default takes effect immediately and preserves pending quotes and orders. Archiving the default clears it. Restoring a plan does not reselect it. Removing saved tiers archives them separately. Active subscribers retain benefits while new purchases and redemptions stop.

### Allowances, renewal and changes

- Choose unlimited use, balance-only use or multiple monetary allowance windows. Billable work falls back to the balance when a window runs out. Reusing a window ID keeps consumption. Period changes apply at the next reset.
- Default windows follow account creation and track each default tier independently. Switching back restores its remaining allowance. Purchasing the default tier starts a timed subscription with its own windows.
- Monthly renewal follows the activation day and local time in the activation zone. Short months use the last day, then return to the original day. Skipped times advance by the clock change. Repeated times use the first occurrence. A later account zone change keeps the original schedule. Saving the catalog replaces legacy offers. A fixed term keeps its expiry until the first monthly renewal sets the new schedule.
- Renewing the same tier extends expiry and keeps usage. Switching ends the previous tier immediately. Unused paid time offsets the new price, or returns in full for a different-tier redemption. Only finite funded periods count. Remaining time is prorated to cents or the funding's finer precision. Future periods count in full. Surplus returns to the original payments. A final refund failure credits the balance. Uncertain refunds stay pending.

### Manage purchases

| Screen | Actions |
| --- | --- |
| **Manage accounts** | Grant, renew, switch or end a subscription. Adjust a balance and inspect its history. |
| **Subscriptions** | Publish a storefront plan. A tier without a price still supports grants, default assignment and redemption. A positive price enables checkout. |
| **Balances** | Set top-up prices and credited amounts. Track adjustments and deductions in the ledger. |
| **Redemption codes** | Grant a balance or a tier with the term recorded at issuance. Optionally set total uses, uses per account and expiration. Disable a code to stop new redemptions. |
| **Orders** | Search subscription purchases and top-ups across accounts. |

Members can select a tier, preview a code or top up by preset or custom amount in **Settings → Billing**. **Usage** shows quotas, resets, daily activity and request details. **Orders** and **Redemption history** preserve separate records.

### Payment providers

Choose [Alipay Vibe Pay](payments.md) under **Billing → Payment providers** for manual CNY payments. Each order retains its original application. Each outgoing request uses the [HTTP request timeout](limits.md#http-storage-and-messaging). Timeouts leave an unconfirmed result for later reconciliation.

### Debug simulator

Set `PAYMENT_DEBUG_ENABLED=true` and restart to enable simulations for the entire deployment. The default is off. A simulation moves no external funds but persists orders, benefits, refunds and balance changes.

Choose success, failure, processing or cancellation. Reopen pending orders from the list. Quotes last up to 15 minutes and require refresh after a restart or catalog change. Members can set automatic outcomes, opt into renewal at expiry or top up to a target below a chosen threshold. Renewal pauses if the offer disappears or its price or duration changes. Turning renewal off keeps the current term. Re-enabling the simulator resumes scheduled Debug orders. Vibe Pay reconciles independently.

## Tool channels

1. Open **Model → Manage tools** and select a feature. Create a named channel with its own URL, credentials and rate. You can use the same provider in multiple channels.
2. Enable the channel. Set [processing limits](limits.md#channel-and-model-limits) where supported. Zero price makes a call free. Leave key replacement off to retain the existing credential.
3. In **Subscriptions**, assign the channel to each eligible tier. MCP accepts multiple services. Disabling an assigned channel suspends access. Remove all assignments before deletion.
4. Check **Request logs** for the channel, rate, quantity and amount. Tools draw on the model allowance windows and balance.

| Feature | Providers | Price basis |
| --- | --- | --- |
| Web search | DeepSeek, OpenSERP | Per 1,000 calls returning results. Web fetch has a separate switch and price per 1,000 calls returning page content. |
| Speech synthesis | DeepSeek, Breeze, audio.cpp | Per 10,000 billable characters. Each Han character counts twice. Only completed segments count, including those completed before an interruption. |
| Speech recognition | DeepSeek, audio.cpp | Per audio hour. Each successful request rounds the reported duration up to whole seconds, including recordings with no transcribed words. |
| Image generation | sd.cpp | Per successfully generated or edited PNG. |
| Document recognition | DeepSeek | Per 1,000 pages in successful OCR responses. Reading further pages of the same result is free. |
| MCP | Streamable HTTP or legacy SSE | Per 1,000 successful tool calls. Individual tools can override the service price. |

For DeepSeek set the API base and key. For OpenSERP use the service URL. Configure Breeze with an HTTP URL, voice mappings and generation parameters. For full synthesis before playback, leave its WebSocket URL blank. Set that URL to stream playback. Failure before the first sample falls back to HTTP.

When [upgrading](upgrades.md#move-selected-administration-settings), configure these channels in the UI. Cloud no longer reads `WEB_SEARCH_*`, `SPEECH_HTTP_URL`, `SPEECH_WS_URL` or deployment-wide Breeze settings.

### Image generation

Run the [sd.cpp HTTP server](https://github.com/leejet/stable-diffusion.cpp/blob/master/examples/server/api.md) with an image model. Choose **Manage tools → Image generation**, select **sd.cpp** and set a base URL reachable from Cloud. A trailing `/v1` is optional. Enter the model ID and Bearer key when required by your deployment. Generation uses `/v1/images/generations` and providing a reference image uses `/v1/images/edits`. The requester receives one PNG per successful operation.

### MCP services

1. Open **Manage tools → MCP**. Give the service a name and select the transport. Use the complete remote endpoint, including path and query. Streamable HTTP and SSE can use different endpoints.
2. Supply any required headers. All users of this service share them. Cloud encrypts their values with `SECRETS_CONFIG_KEY`. To clear them, enable replacement and submit an empty list.
3. Run **Test connection**, then **Fetch tools**. Review the entire draft, enable tools and save. Refresh retains prices and switches by original name. A rename creates a new entry. Cancellation or a failed fetch preserves the published catalog.
4. Set a default price per 1,000 calls. A blank tool price inherits it. An explicit zero is free. One call each at rates 5, 20 and 0 costs 0.025 in total.
5. In **Subscriptions → Features and storage → Available MCP**, choose explicit services or **All services** to include future enabled services too. An empty selection disables MCP. The agent sees enabled native tools and the resource and prompt helpers for each assigned service.

The saved input and output schemas appear in [Code Mode](../../pkg/codemode/README.md) under a namespace for each service. Cloud checks rights and prices immediately before each call. Successful executions count once, including empty results. The four resource and prompt helpers use the service rate. Discovery, connection tests, errors, `isError` responses, timeouts and cancellations are free.

### audio.cpp

Run [audiocpp_server](https://github.com/0xShug0/audio.cpp/blob/main/app/server/README.md) separately and register the models there. Create separate recognition and synthesis channels in **Manage tools**. They can share an HTTP base URL reachable from Cloud, with or without a final `/v1`.

Use **Fetch models** or enter the registered ID. Cloud reads [model metadata](https://github.com/0xShug0/audio.cpp/blob/main/app/server/api.md#get-v1models) at runtime. A model with `mode=streaming` supports streaming before it has loaded. Missing metadata falls back to regular requests.

Choose a distinct alias for each voice. Use **Fetch voices** or enter an ID directly. IDs can coincide across sources.

| Source | ID | Request |
| --- | --- | --- |
| Model built-in | Native speaker ID | `request.voice_id` on `/v1/tasks/stream` or `/v1/tasks/run` |
| Server preset | Preset or shared voice name, blank for the server default | `voice` on `/v1/audio/speech`, omitted for the default |

Two aliases can use the same ID with different sources. Choose the default alias for accounts without a matching preference. For server presets, enter both the model's PCM sample rate in Hz and channel count (mono or stereo) to stream the first segment. With both set to automatic, Cloud reads the format from the first segment's WAV and streams subsequent segments of that utterance. Built-in voice chunks already include WAV headers.

For live dictation, enable [WebSocket forwarding and unbuffered streaming](api.md#live-dictation). Assign each channel to the relevant subscription tiers and test the microphone and message playback with an account on those tiers.

## Authentication

### Browser sign-in and email

- **OIDC.** Set `OIDC_PROVIDERS`. Register a callback such as `https://clara.example.com/api/oidc/<name>/callback` for every origin. Loopback development supports HTTP. Users link identities explicitly. Reauthentication needs provider support for `max_age=0` and `auth_time`.
- **Passkeys.** Set `ACCOUNT_PASSKEYS=true`. Credentials belong to the web domain. Use a stable HTTPS origin or `http://localhost:8080` locally. Keep a login method available for enrolling a new domain.
- **Email changes.** Set `SMTP_ADDR` and `SMTP_FROM` plus `SMTP_USERNAME` and `SMTP_PASSWORD` when required. `SMTP_TLS_MODE` defaults to `starttls`. Use `tls` for direct TLS. Users reauthenticate and verify the new address. Cloud notifies the previous address and revokes other sessions.

### Nostr

Enable `ACCOUNT_NOSTR=true` for NIP-07, NIP-46 `bunker://` and local `nsec` or hex-key signing. Unlinked keys require self-service registration on first login.

- API clients send `POST /api/nostr/login` with `Authorization: Nostr <base64 event>`. Sign a kind `27235` event with `u` set to the full public request URL and `method` set to `POST`. To set the initial time zone, send JSON such as `{"timezone":"Asia/Shanghai"}` and put the hex SHA-256 of the exact body in the `payload` tag. Each event can sign in once within the timestamp window. The response contains `token` and `account`. Use the token as Bearer authorization for subsequent requests.
- To check Nostr admission, create a service credential in gulugulu-auth and set `NOSTR_AUTHZEN_TOKEN`. When upgrading, set `NOSTR_AUTHZEN_TOKEN` to the existing service credential. Set `NOSTR_AUTHZEN_PDP_URL` to the gateway origin for discovery, or set `NOSTR_AUTHZEN_EVALUATION_URL` to its full evaluation endpoint. Both HTTP and HTTPS are supported, including `http://gulugulu-auth:8080` on an internal network. Grant `is_custodied` for the hosted-public-key requirement or `is_custodied_and_phone_verified` for the hosted-public-key and verified-phone requirement. Grant both actions if administrators may switch between them.
- Select the requirement in **Administration → System → Runtime settings → Account**. Checks are off by default. When a requirement is active, Clara checks admission during Nostr sign-in and whenever authenticating a session issued through Nostr. Clara caches allow and deny decisions for `NOSTR_AUTHZEN_CACHE_TTL` (default `10m`) within the current settings revision. Set it to `0s` to evaluate every check with the gateway. Each gateway request uses the [HTTP request timeout](limits.md#http-storage-and-messaging).

## Blob storage

The database and object store are independent. `BLOB_BACKEND=localfs` stores bytes under `DATA_ROOT/blobs`. Move existing objects before switching backends. New objects use SHA-512 names and IEEE CRC32 checks. Earlier SHA-256 keys still support reads and deduplication.

### Connect an S3 bucket

With `BLOB_BACKEND=s3fs`, set `S3_BUCKET`, `S3_ACCESS_KEY_ID`, and `S3_SECRET_ACCESS_KEY`. Use a dedicated `S3_PREFIX` per deployment. `S3_REGION` defaults to `us-east-1`. Set the signing region required by your provider. An empty `S3_ENDPOINT` uses the Amazon S3 regional endpoint. A custom endpoint uses path-style addressing. AWS S3 credentials require `s3:ListBucket` on the bucket and `s3:GetObject`, `s3:PutObject`, and `s3:DeleteObject` on the object prefix.

Replace any older `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` and `AWS_SESSION_TOKEN` settings with their `S3_*` equivalents. Supply these through your deployment if you used a configuration file, SSO or role. Keep the same prefix, bucket and endpoint. Restart after rotating temporary credentials.

### Choose how browsers transfer files

Both directions default to `relay` through Cloud.

- **Direct upload.** Use `S3_UPLOAD_MODE=presigned` to stage a signed PUT in the private bucket. Cloud verifies it before publication. Allow PUT, `Content-Type` and `If-None-Match` for the web origin in CORS. Browsers send the signed `Content-Length`. Set `S3_PUBLIC_ENDPOINT` for a separate browser-facing path-style endpoint. `S3_PRESIGN_TTL` defaults to five minutes.
- **Redirect.** Set `S3_DOWNLOAD_MODE=redirect` to authorize before returning a 302. Omit `S3_CDN_URL` to use the browser S3 endpoint or set it to a CDN path prefix.
- **Signed CDN.** With `S3_CDN_SIGNED=true`, forward the object path and signed query unchanged and respect private caching. Set `S3_CDN_SIGNING_HOST` if the origin Host differs. Allow cross-origin GET for text editors. A standard R2 custom domain alone cannot validate R2 S3 signed URLs.
- **Public copies.** With `S3_CDN_SIGNED=false`, map the CDN to a separate `S3_CDN_PUBLIC_BUCKET` on the same API and signing region. Grant write and cleanup access. Anyone holding a URL can read that delivery copy. Set the CDN cache duration at deployment.

Ordinary files support anonymous delivery. Memories, instructions, the index and pack downloads stay private. Keep delivery `downloads/` longer than the signature lifetime. For private `.transfers/`, allow enough lifecycle retention for ongoing PUTs, verification and confirmation. A storage lifecycle policy can remove a staged object independently of Clara.

The [direct upload API](api.md#library-transfers) accepts progress after a PUT has started. Cloud reserves the [upload idle interval](limits.md#uploads-and-attachments) plus one ordinary HTTP timeout for progress or confirmation after the signature expires. A higher byte count can extend that same window from the time of the report. Verification renews the window while Cloud reads the staged data. Reporting the same byte count or reading status cannot prolong the window. The original signature expiry stays fixed.

### Inspect storage use

**System → File management** finds objects by digest prefix or reference status. Inspect their MIME types, content, paths and referring accounts, including trash. Sharing alone adds no reference. Sort by size, creation or last use. Last use tracks writes, reuse and releases.

Permanent deletion affects all accounts. Referenced objects require a second confirmation. Removing a skill manifest removes the directory. If cleanup fails after the reference update, retry the failed objects from the result dialog. [Storage internals](storage.md)

### Archive storage

The worker uses `DATA_ROOT/archives/<job-id>` for uploaded parts, source references, expanded data, archive output, central records and a SQLite index. Allow disk space for compressed and expanded data at the same time. S3 deployments cache imports and exports in `.transfers/archives/`. Extracting a stored file reads the existing object without uploading another copy to S3. Select the existing S3 relay or presigned upload mode and relay or redirect download mode. Direct browser part uploads require a CORS policy exposing the `ETag` response header.

The worker requeues interrupted jobs at startup. Completed results, failed jobs, and inactive uploads expire after `BLOB_GRACE` (24 hours by default). Cancelled jobs are eligible immediately. Cleanup runs at minute intervals between jobs and retries later on failure. An open download, an active worker, a relay part being received or a pending conflict decision keeps the relevant data available. A direct part grant and increasing byte reports can extend upload retention beyond the grace period without changing the signature expiry. Reissue a download ticket from the job while the result is cached.

## Request and audit logs

Request history defaults to 30 days and 100,000 completed records. Audit history defaults to 90 days. Filter by date or export JSONL. Administrators can clear completed requests for a selected range.

Request logs capture text by default. The retention policy can disable capture or adjust the independent input and output limits, each initially 2 MiB. Oversized text is dropped for that side. JSONL includes metadata by default and can include retained bodies.

## Service logs

Runtime logs go to stderr with color on interactive terminals. `STD_LOG_LEVEL` defaults to `info`. Use `DEBUG=true` for local debugging or `LOG_FILE` for an additional JSON log rotated by the deployment. Set `GLUGLOG_ENDPOINT` for batched remote logs. Each batch uses the HTTP timeout in effect when the collector accepts the record. Changing the timeout drains the previous batch first. The tenant defaults to `default` via `GLUGLOG_TENANT_ID` and `GLUGLOG_LEVEL` independently defaults to `info`.
