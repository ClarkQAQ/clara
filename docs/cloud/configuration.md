# Cloud configuration

Startup environment variables are listed in [`.env.example`](../../.env.example). See [local setup](README.md#local-setup) for the first startup.

## Runtime settings

In **Administration → Runtime settings**, configure account registration, Agent concurrency, the per-file size limit, and trash retention. The database stores the settings, and the audit log records changes. Entries in the trash follow the expiration recorded at deletion. Environment variables configure the database connection and startup keys.

Open **Administration → System → Processing limits** (`/admin/limits`) to configure file-type overrides and per-feature limits. See [runtime limits and complete results](limits.md) for defaults and continuation behavior.

Under **Account**, enable **SSH connections** to let accounts configure SSH hosts and keys and use them with Cloud Agents. SSH starts disabled. Turning it off disconnects SSH commands, SFTP transfers, probes and jump hosts immediately. A process already detached on a remote host can continue running. Device connections through Clara Code remain available.

Open **Administration → Accounts → Manage connections** for the account you want to manage. Changes appear in that account's **Settings → Connections**.

- **SSH connections** lets you add, edit, test, enable or delete hosts. If the account has no key, saving the first host creates a key for that account. Open the host to copy its public key for installation on the server. Before deleting a jump host, change the upstream connection on hosts that use it.
- **SSH keys** lets you create named keys, copy public keys and delete unused keys.
- **Local devices** lists computers that have connected through [`clara-code device`](../device-agent/README.md). Rename a computer or pause and resume device access independently of Cloud model access. Revoking the login ends both. Sign-ins used only for models can be revoked under **Active sessions**.

Administrators can edit saved SSH settings while SSH is off. Testing a connection requires SSH to be enabled and the account to be active. Re-enabling SSH restores access to hosts marked enabled.

Under **Agent**, turn personal Agent heartbeats on or off for the whole deployment and set the interval between checks. Heartbeats start enabled with a two-hour interval. The minimum interval is 1 ms. A shorter interval brings forward scheduled checks without delaying earlier requests. A longer interval applies after the next check finishes.

Disabling heartbeats stops new scheduled checks and checks triggered by follows. Running checks finish normally. Users can still chat, run automations, view activity, and edit follows. When heartbeats resume, each Agent handles overdue checks and pending follows in a single run.

## Blob storage

- Open **Administration → File management** (`/admin/blobs`) to find objects by digest prefix or reference status, check MIME types, preview or download content, and inspect the accounts and paths that reference each object. The account list includes files in trash. Sharing access alone does not count as a reference.

  Sort by size, creation time, or last use in either direction. Last use tracks writes, reuse, and reference releases. Reading a file leaves this time unchanged.

  Permanent deletion applies across all accounts. Review the impact and confirm a second time for referenced objects. Deleting a skill manifest removes the skill directory. If storage cleanup fails, the reference changes have already committed. Retry the failed objects from the result dialog.

- `BLOB_BACKEND=localfs` stores objects under `DATA_ROOT/blobs`. Blob storage is independent of the database. Migrate existing objects before switching blob backends.

  With `BLOB_BACKEND=s3fs`, set `S3_BUCKET`, `S3_ACCESS_KEY_ID`, and `S3_SECRET_ACCESS_KEY`. Use a dedicated `S3_PREFIX` per deployment. `S3_REGION` defaults to `us-east-1`. Set the signing region required by your provider. An empty `S3_ENDPOINT` uses the Amazon S3 regional endpoint. A custom endpoint uses path-style addressing. AWS S3 credentials require `s3:ListBucket` on the bucket and `s3:GetObject`, `s3:PutObject`, and `s3:DeleteObject` on the object prefix.

  `S3_UPLOAD_MODE` and `S3_DOWNLOAD_MODE` default to `relay`, which transfers files through the server. With `S3_UPLOAD_MODE=presigned`, the browser uploads with a presigned PUT to a staging prefix in the private bucket. The server verifies the object before publishing it. Configure S3 CORS for the web app origin to allow PUT, `Content-Type`, and `If-None-Match`. The browser automatically sends the signed `Content-Length`. To override `S3_ENDPOINT` for browsers, set `S3_PUBLIC_ENDPOINT` to a browser-accessible path-style S3 API endpoint. `S3_PRESIGN_TTL` defaults to `5m`.

  With `S3_DOWNLOAD_MODE=redirect`, the server checks download credentials before returning a 302. Omit `S3_CDN_URL` to use the browser S3 API endpoint. With a CDN URL, the object key is appended to its base path. `S3_CDN_SIGNED=true` uses a presigned S3 GET. The CDN should forward the path and signed query parameters as received and respect private response caching rules. If the origin uses a different Host, set `S3_CDN_SIGNING_HOST` to the actual origin Host. Allow cross-origin GET from the web app origin so editors can read text. A standard Cloudflare R2 custom domain cannot validate R2 S3 presigned URLs on its own.

  With `S3_CDN_SIGNED=false`, set a separate `S3_CDN_PUBLIC_BUCKET` and map the CDN base URL to it. The delivery and private buckets use the same S3 API and signing region. Server credentials must allow writes and cleanup on the delivery bucket. Public URLs serve copies from the delivery bucket and work for anyone who has the URL. The deployment controls the CDN cache duration.

  Anonymous delivery applies to ordinary files. Memories, instructions, the index, and pack downloads use private delivery. Add lifecycle rules for `.transfers/` under `S3_PREFIX` in the private bucket and for `downloads/` in the delivery bucket. Set their retention longer than the signature lifetime.

  New objects use SHA-512 content digests as names and are checked against IEEE CRC32. Existing SHA-256 objects remain readable and eligible for deduplication under their original keys, so upgrades can leave them in place.

  When upgrading from earlier versions, move `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, and any temporary `AWS_SESSION_TOKEN` to `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY`, and `S3_SESSION_TOKEN`, respectively. Deployments previously using AWS configuration files, SSO, or IAM roles must source credentials through the deployment system and set the same variables. Restart after rotating temporary credentials. Keep the same bucket, prefix, and endpoint to access existing objects.

## Authentication

- Set `OIDC_PROVIDERS` to enable OIDC. Register a full callback URL with the provider for each web origin, such as `https://clara.example.com/api/oidc/<name>/callback`. For local development, use HTTP on `localhost` or `127.0.0.1`. Users explicitly link external identities in **Account and security**. OIDC reauthentication for sensitive actions requires provider support for `max_age=0` and an `auth_time` claim.
- Set `ACCOUNT_NOSTR=true` to enable Nostr sign-in. The WebUI supports NIP-07 browser extensions, NIP-46 `bunker://` URLs, and local signing with an `nsec` or hex private key. Users can link a key in **Account and security**. First-time sign-in with an unlinked key requires self-service registration to be enabled.
- API clients send `POST /api/nostr/login` with `Authorization: Nostr <base64 event>`. Sign a kind `27235` event with `u` set to the full public request URL and `method` set to `POST`. To set the initial time zone, send JSON such as `{"timezone":"Asia/Shanghai"}` and put the hex SHA-256 of the exact body in the `payload` tag. Each event can sign in once within the timestamp window. The response contains `token` and `account`. Use the token as Bearer authorization for subsequent requests.
- To check Nostr admission, create a service credential in gulugulu-auth and set `NOSTR_AUTHZEN_TOKEN`. When upgrading, set `NOSTR_AUTHZEN_TOKEN` to the existing service credential. Set `NOSTR_AUTHZEN_PDP_URL` to the gateway origin for discovery, or set `NOSTR_AUTHZEN_EVALUATION_URL` to its full evaluation endpoint. Both HTTP and HTTPS are supported, including `http://gulugulu-auth:8080` on an internal network. Grant `is_custodied` for the hosted-public-key requirement or `is_custodied_and_phone_verified` for the hosted-public-key and verified-phone requirement. Grant both actions if administrators may switch between them.
- Select the requirement in **Administration → Runtime settings → Account**. Checks are off by default. When a requirement is active, Clara checks admission during Nostr sign-in and whenever authenticating a session issued through Nostr. Clara caches allow and deny decisions for `NOSTR_AUTHZEN_CACHE_TTL` (default `10m`) within the current settings revision. Set it to `0s` to evaluate every check with the gateway. The total gateway timeout is `NOSTR_AUTHZEN_TIMEOUT` (default `2s`).
- Set `ACCOUNT_PASSKEYS=true` to enable passkeys. Passkeys are bound to the current web domain. Use a stable HTTPS domain in production or `http://localhost:8080` locally. Before changing domains, make sure users can still sign in with a password or linked OIDC identity so they can add a passkey on the new domain.
- Email address changes use SMTP. Set `SMTP_ADDR` and `SMTP_FROM`. If authentication is required, also set `SMTP_USERNAME` and `SMTP_PASSWORD`. The default is `SMTP_TLS_MODE=starttls`. Use `tls` for a direct TLS connection. Users reauthenticate before verifying a new address. The old address receives a notice after the change, and other sessions are revoked.

## Model gateway and billing

- Open **Administration → Channel management** from the account menu. Create a model channel and configure Responses, Chat Completions, or both. In **Model management**, create an exposed model and order its candidates. Each candidate may use one key or all enabled keys. Automatic mode tries candidates in order. Manual mode tries keys only for the selected candidate. The gateway passes matching protocols through and uses `clara/pkg/model/relay` to convert between protocols. It supports Responses compaction and WebSockets. Cached continuation context is isolated by account. Clients must resend context if the cache is lost.
- Add upstream model IDs manually or fetch the channel catalog and select models in bulk. Each model follows the channel protocols unless you pin it to a supported outbound protocol. The gateway resolves the protocol separately for each candidate using the upstream model ID. Refreshing the catalog preserves overrides. Older channels and backups without overrides continue to use channel settings.
- Deleting a channel removes its candidates from every managed model. Removing an upstream model or key from a channel removes only candidates that reference that upstream model or explicitly select that key. Candidates that use all enabled keys remain in place. If the selected candidate is removed, the first remaining candidate takes its place. If none remain, Clara keeps the model and its pricing but disables API and in-app access.
- Each account has one model relay API key. In **Settings → Security**, users can copy the model API base URL and copy or rotate their key. Clara encrypts readable keys with `SECRETS_CONFIG_KEY`. If only a digest is available, the page shows the key suffix. Rotating the key issues a copyable replacement and immediately invalidates the old key.
- Channel keys, custom headers, and JSON parameters are encrypted with `SECRETS_CONFIG_KEY`. Opening the model channel editor retrieves the key and header values together in an audited administrator request and displays them in plain text. Custom headers override default authorization and are also used when fetching upstream `/v1/models`. A model can have a fixed reasoning effort and a display name. The Agent sends the fixed reasoning effort to the upstream, and an empty display name uses the default name. Request-level reasoning settings take precedence over channel parameters.
- Set `BILLING_CURRENCY` before startup. The example uses `CNY`. The ledger currency is saved when the database is initialized. Model prices are per million tokens. The default price and each pricing period have a name. Administrative request logs retain the price selected when the request began and its final amount.
- When editing a model in Administration, configure recurring prices for whole weekdays or time ranges in the model's time zone. For example, use one price all day Monday, Wednesday, and Friday, and another from 17:00 to 22:00 on Tuesday, Thursday, and Saturday. A period includes its start time and excludes its end. If it ends earlier than it starts, it continues into the next day. Periods cannot overlap. Other times use the base price. Request logs record the price selected at the request start time.

## Subscriptions and balances

- In **Administration → Subscriptions** (`/admin/subscriptions`), create one plan per card. Plans share a headline, description, notes and links, publication status, and a monthly or permanent term across their tiers. Drag cards to reorder the storefront. The drag handle also accepts arrow keys, Home, and End. Each tier has a stable ID, selector label, optional price, quota windows, rights, and optional list of icons and text. Custom lists affect presentation only. An empty list shows the configured benefits.
- Use the plan editor or card menu to select one optional default tier. It supplies features and allowances to every account without an active subscription, including existing accounts and those whose subscriptions have ended. Its default term does not apply. Changing or clearing the selection takes effect immediately. Archiving the default clears the selection. Restoring a plan leaves it unselected. Removing saved tiers from the editor moves them to a separate archived plan. Active subscribers keep their benefits and usage while new purchases and redemptions for those tiers stop.
- Configure storage, personal Agent and automation access, tool channels, and available models separately for each tier. With no active subscription and no default, accounts can use ordinary models against their balance. They have no tier features or allowance. When storage is disabled, users can still read, download, shrink, and delete existing files. Conversations and automation definitions are retained.
- An active or default tier with an empty model list permits all enabled models, including those requiring a tier. Selecting any models restricts that tier to the selected IDs, including for ordinary models. Each model's API and in-app switches still apply independently. The backup importer discards old additional-model grants and preserves explicit available-model lists, including those on archived tiers.
- Changing only the default tier preserves outstanding quotes and pending orders, including top-ups.
- Default allowances reset on cycles measured from account creation. Each account tracks usage separately for each default tier. Returning to a tier within the same cycle restores its remaining allowance. Publishing is independent of the default selection. Buying the default tier starts a subscription with its own term and usage windows.
- In **Administration → Accounts** (`/admin/accounts`), use the row menu to grant, renew, change, or end a subscription, adjust a balance, or inspect the account’s balance history.
- Configure a tier for unlimited model and tool usage, balance-only usage, or multiple simultaneous monetary allowances. Token counts are priced at the selected model rate. When a window runs out, further billable usage draws on the balance. Members see the remaining percentage and reset time for each window. Edits to a tier apply to active subscriptions. Keeping a window ID preserves its consumption, and a new window period takes effect at the next reset.
- Publish a plan to list it in **Settings → Billing** (`/settings/subscription`) and **Settings → Usage** (`/settings/usage`). A tier without a price remains visible and available for default assignment, administrative grants, and redemption. Set a positive price to enable checkout. Members can open the current plan, switch tiers in its selector, or view all plans in the configured order. Usage shows remaining allowances, request statistics, daily activity, and current and past requests.
- Monthly terms use the activation day and local time in the account time zone at activation. If a month lacks that day, renewal falls on its last day and returns to the original day in longer months. A skipped local time moves forward by the clock change. A repeated time uses the first occurrence. Changing the account time zone leaves existing renewal dates intact. Legacy fixed-duration prices do not become calendar-month prices. Saving the plan catalog replaces legacy offers with the configured tier prices. Existing subscriptions keep their expiration. When a fixed-term subscription first renews monthly, the previous expiration and the account time zone at renewal establish its monthly schedule. The member can then enable automatic renewal.
- Buying or redeeming the active subscription’s tier extends the expiration without resetting usage. Switching tiers ends the previous subscription immediately. For a purchase, unused paid time offsets the new price. A redemption of a different tier returns the full residual value. Only finite paid periods with recorded funding contribute. Each period is prorated by time remaining, rounded to cents or the finer precision of its funding. Future paid periods contribute their full value. Surplus is refunded to the original payments. A confirmed refund failure credits the balance, and an unresolved refund stays pending.
- In **Administration → Balances** (`/admin/balances`), configure top-up prices and credited amounts and inspect balance history across accounts. Members can top up with a preset or a custom amount from **Billing** or **Usage**. **Billing** shows the current balance and links to the balance history (`/settings/balance`). Balances cover model and tool usage. Usage deductions and balance adjustments are indexed in the same SQL database as the account and recorded in the balance transaction.
- In **Administration → Redemption codes** (`/admin/redemption-codes`), issue a code for a specific tier or a balance credit. Subscription codes retain the plan term at issuance. Total uses, per-account uses, and expiration are independent and optional. Disable a code to stop new redemptions. Members can preview and confirm a code in **Settings → Billing**. **Orders** (`/settings/orders`) lists subscription purchases and top-ups. **Redemption history** (`/settings/redemptions`) lists redeemed codes and the benefits received. Administrators can search across accounts in **Orders** (`/admin/orders`).

### Payment providers

Configure [Alipay Vibe Pay](payments.md) under **Administration → Billing → Payment providers** (`/admin/payment-providers`). The current enabled application accepts manual CNY top-ups and subscription payments. Each order keeps its original application for status checks, cancellation and refunds. Sandbox payments grant the same credits and subscriptions on this deployment as production payments.

`PAYMENT_HTTP_TIMEOUT` is the timeout for each outgoing gateway request. It defaults to `30s` so a stalled request releases the reconciliation worker. Set it to `0` to let the calling context control the deadline. Timeouts leave the result unconfirmed and the server checks it again.

### Debug simulator

Set `PAYMENT_DEBUG_ENABLED=true` and restart to enable the Debug simulator for **all accounts** on the deployment. It is off by default. Simulations move no external money, but completed orders, subscriptions, refunds, and balances persist in the database.

The simulator supports success, failure, processing, and cancellation. Pending orders can be reopened from the order list. Quotes last up to 15 minutes and must be refreshed after a catalog change or server restart. Each account can select automatic payment and refund outcomes in its order settings.

With the simulator enabled, a member can opt into renewal of a finite term at expiration or automatic top-up from below a threshold to a target balance. Renewal pauses if the selected offer is withdrawn or its price or duration changes. Turning off renewal leaves the current subscription in place until expiration. The server resumes scheduled Debug orders when the simulator is enabled. Vibe Pay reconciliation runs independently.

## Request and audit logs

- Request logs retain completed requests for 30 days and up to 100,000 records by default. Audit retention defaults to 90 days. In Administration, set retention, filter by date range, or export JSONL. An administrator can clear completed requests in a specified range.
- Request logs capture full input and output text by default. Administrators can turn it off in the retention policy, which also sets separate input and output size limits of 2 MiB each by default. Text exceeding a limit is discarded on that side. JSONL exports metadata by default and can optionally include saved bodies.

## Tool channels

1. In **Administration → Tool management** (`/admin/tool-channels`), open Search, Speech synthesis, Speech recognition, Document recognition, or MCP.
2. Create and enable a channel. Each instance has its own name, provider, endpoint, credentials, and fixed prices in `BILLING_CURRENCY`. Multiple channels can use the same provider. A price of zero makes the operation free. DeepSeek keys are encrypted with `SECRETS_CONFIG_KEY`. Leave key replacement off to keep the saved key.
3. Use **Processing limits** for [channel-specific settings](limits.md#channel-and-model-limits) where available. MCP uses the system tool deadline and output page size.
4. In **Administration → Subscriptions**, edit each tier and select a channel for each feature you want to enable. MCP supports multiple services. Disabling an assigned channel suspends access. Remove all assignments before deleting it.

| Feature | Providers | Price basis |
| --- | --- | --- |
| Web search | DeepSeek, OpenSERP | Per 1,000 calls returning results. Web fetch has a separate switch and price per 1,000 calls returning page content. |
| Speech synthesis | DeepSeek, Breeze, audio.cpp | Per 10,000 billable characters. Each Han character counts twice. Only completed segments count, including those completed before an interruption. |
| Speech recognition | DeepSeek, audio.cpp | Per audio hour. Each successful request rounds the reported duration up to whole seconds, including recordings with no transcribed words. |
| Document recognition | DeepSeek | Per 1,000 pages in successful OCR responses. Reading further pages of the same result is free. |
| MCP | Streamable HTTP or legacy SSE | Per 1,000 successful tool calls. Individual tools can override the service price. |

For DeepSeek, use the API base URL and the key for that instance. For OpenSERP, enter the service URL. For Breeze, configure the HTTP URL, voice mappings, and generation parameters. Tool charges share the model allowance windows and account balance. Request logs retain the selected channel, rate, quantity, and amount.

For Breeze message playback, leave the WebSocket URL blank on servers that synthesize speech slower than real time. The WebUI waits for the entire HTTP synthesis to finish before playing. To play audio as it arrives, enter the WebSocket URL explicitly. If the WebSocket connection fails before the first audio sample, Cloud retries over HTTP and the WebUI waits for synthesis to finish.

For [upgrades](upgrades.md#search-speech-and-document-recognition), Cloud no longer reads `WEB_SEARCH_*`, `SPEECH_HTTP_URL`, `SPEECH_WS_URL`, or deployment-wide Breeze settings. For backup transfers, include tool channels with a catalog that refers to them unless the destination already has the referenced instances.

### MCP services

1. Open **Tool management → MCP** and create a channel. Enter the service name, transport, and full remote endpoint, including the path and any query parameters. A Streamable HTTP endpoint and an SSE endpoint can have different URLs. Cloud supports remote tools only.
2. For authenticated services, add the request headers required by the provider, such as `Authorization` or `X-API-Key`. Cloud encrypts these values with `SECRETS_CONFIG_KEY` and uses the same headers for all users of this service. Leave replacement off to retain saved headers. To remove them, enable replacement and save an empty list.
3. **Test connection** checks initialization. **Fetch tools** reads all pages of the upstream catalog into the draft. Review additions and removals, enable the tools to publish, then save. Refreshing a draft preserves enabled states and prices by original tool name within the service. A rename removes the previous tool and adds a new one. Canceling or a failed fetch leaves the published catalog unchanged.
4. Set the default service price in the ledger currency per 1,000 calls. A blank tool price follows the service price, while an explicit `0` makes that tool free. For a default of 5, a route tool priced at 20, and a free weather tool, one successful call to each of a default-priced tool, routing, and weather costs 0.025 in total.
5. Under **Subscriptions → Features and storage → Available MCP**, select the services for each tier. An empty selection disables MCP, including on older tiers. An explicit list stays fixed even when it contains every current service. **All services** also grants future enabled services. Only enabled tools from saved catalogs are available. Active subscriptions take precedence over the default tier. Without either, the account has no MCP access.

Cloud checks access and resolves the price immediately before each call. A successful execution counts once, including a successful action with an empty result. Connection tests, tool discovery, local searches, errors (including `isError`), timeouts, and canceled calls incur no charge. Request logs include the service, tool, transport, price snapshot, quantity, and outcome. Paid calls use the same allowance and balance rules as other tool channels.

### audio.cpp

Run [audiocpp_server](https://github.com/0xShug0/audio.cpp/blob/main/app/server/README.md) separately and register your models there. Create one channel per task in **Tool management** and select **audio.cpp**. The two channels can share an HTTP base URL such as `http://127.0.0.1:8081`. Use an address reachable from Cloud. A trailing `/v1` is optional.

Use **Fetch models** to select a registered ID for the task or type it directly. Cloud checks [model metadata](https://github.com/0xShug0/audio.cpp/blob/main/app/server/api.md#get-v1models) at runtime. A model with `mode=streaming` can stream even when it hasn't loaded yet. If metadata is unavailable, Cloud uses regular requests.

For synthesis, give each voice a unique alias and choose a source. **Fetch voices** reads declared built-in speakers and the server voice list for the selected model. The server may mix sources or omit speakers. You can always enter an ID manually.

| Source | ID | Request |
| --- | --- | --- |
| Model built-in | Native speaker ID | `request.voice_id` on `/v1/tasks/stream` or `/v1/tasks/run` |
| Server preset | Preset or shared voice name, blank for the server default | `voice` on `/v1/audio/speech`, omitted for the default |

Two aliases can use the same ID with different sources. Choose the default alias for accounts without a matching preference. For server presets, enter both the model's PCM sample rate in Hz and channel count (mono or stereo) to stream the first segment. With both set to automatic, Cloud reads the format from the first segment's WAV and streams subsequent segments of that utterance. Built-in voice chunks already include WAV headers.

For live dictation, enable [WebSocket forwarding and unbuffered streaming](api.md#live-dictation). Assign each channel to the relevant subscription tiers and test the microphone and message playback with an account on those tiers.

## Local media commands

Cloud enables `ffmpeg` and `ffprobe` by default. Set `FFMPEG_ENABLED=false` and restart Cloud to remove both commands from the Agent's local Bash shell. Existing conversations receive the updated command list on their next request and retain earlier context. The WebAssembly module remains embedded in the binary. This setting leaves standalone go-bash, Clara Code, remote SSH commands and speech recognition unchanged.

## Service logs

- Runtime logs go to stderr and are colored by level in interactive terminals. `STD_LOG_LEVEL` defaults to `info`, and `DEBUG=true` enables local debug logging. Set `LOG_FILE` to also write JSON logs. The deployment handles log rotation.
- Set `GLUGLOG_ENDPOINT` to batch runtime logs to Gluglog. `GLUGLOG_TENANT_ID` defaults to `default`. `GLUGLOG_LEVEL` controls the upload level independently and defaults to `info`.

### Archive storage

The worker uses `DATA_ROOT/archives/<job-id>` for uploaded parts, source references, expanded data, archive output, central records and a SQLite index. Allow disk space for compressed and expanded data at the same time. S3 deployments cache imports and exports in `.transfers/archives/`. Extracting a stored file reads the existing object without uploading another copy to S3. Select the existing S3 relay or presigned upload mode and relay or redirect download mode. Direct browser part uploads require a CORS policy exposing the `ETag` response header.

The worker requeues interrupted jobs at startup. Completed results, failed jobs, and inactive uploads expire after `BLOB_GRACE` (24 hours by default). Cancelled jobs are eligible immediately. Cleanup runs at minute intervals between jobs and retries later on failure. An open download, an active worker, or a pending conflict decision keeps the relevant data available. Reissue a download ticket from the job while the result is cached.
