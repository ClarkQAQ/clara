# Clara

Clara runs a conversation Agent and one personal Agent per account in a single Go service. The personal Agent can create, follow up on, and manage conversations on the same account. Application data uses Ent with local SQLite by default. Account workspaces use content-addressed blob storage.

## Local setup

Install Go 1.27, Bun, and the Protocol Buffers compiler `protoc`, and make them available on PATH. `go.mod` pins Clara Code and Gluglog versions from Forgejo. This repository maintains the go-bash source in `pkg/go-bash/`.

```sh
sh scripts/verify-go-modules.sh
(cd web && bun install --frozen-lockfile)
go generate ./...
cp .env.example .env
go run . keygen
```

The verification script downloads dependencies and uses a temporary module manifest to invoke `go mod verify` with the downloaded names of replacement modules. Running `go mod verify` directly triggers a [known Go verification issue for short module paths](https://github.com/golang/go/issues/49118). To develop with a sibling Clara Code checkout, create a local workspace with `go work init . ../clara-code`.

Copy both keys printed by `keygen` into the local `.env`. A valid `SECRETS_CONFIG_KEY` is required. The service exits before opening the database if it is missing or malformed.

```sh
go run . server
```

The service listens on `http://127.0.0.1:8080` by default. A new database allows password registration. The first account successfully created, including through a configured OIDC provider, becomes an administrator. Disable password registration in **Administration → Runtime settings**. Use `go run . admin admin@example.test` to promote a registered account. Repeating the command is safe, and it returns an error if the address has no account. Build a production binary with embedded web assets using `go build -o clara-cloud .`. Keep the data directory on persistent storage and use one service process per directory.

To connect an upstream model, sign in as an administrator, create a channel in **Administration → Model channels**, then create a model in **Administration → Models** and add the channel as a candidate. For local tests with the deterministic model, start with `go run . server --demo`.

When `DATABASE_URL` is empty, the service uses `DATA_ROOT/clara-ent.sqlite3` with WAL enabled. Supply a PostgreSQL URL to use a dedicated database. The database user needs permission to initialize the tables, and only one service process should use a database. Ent initializes the schema and applies compatible incremental changes at startup. The `admin` command connects to an initialized database. Older split databases and automatic legacy data migration are unsupported. Switching backends leaves the existing data and blobs in place.

### Migrate standalone attachment messages in a development database

Before deploying the new version, run `go run . migrate-message-attachments --dry-run` to inspect existing messages. Stop the development service and back up the database, then run `go run . migrate-message-attachments --apply` with the same `.env`. The migration preserves original message references and file paths and reassigns timeline sequence numbers. Refresh open pages after restarting the service.

## Runtime settings

In **Administration → Runtime settings**, configure account registration, session lifetime, Agent concurrency, subscription tiers, file and storage quotas, trash retention, and Breeze voices and generation parameters. The database stores the settings, and the audit log records changes. Session lifetime applies to newly issued sessions. Shortening trash retention can expire Wiki pages and knowledge spaces that already exceed the new retention period. Ordinary files follow the expiration recorded at deletion. Environment variables configure the Breeze address, database connection, and startup keys.

### Upgrade deployments that configured a model through environment variables

Before upgrading, create a channel in **Administration → Model channels** using the previous `MODEL_ENDPOINT`, `MODEL_API_KEY`, and `MODEL_PROTOCOL` values. In **Administration → Models**, use the previous `MODEL` value as both the model API ID and the candidate's upstream model name to preserve existing conversation and client references. Enable the model for the app and API where needed. If a model with that ID is already managed, check its channel and availability settings. Remove the old variables from the deployment environment after moving the configuration. The Agent's default is the first app-enabled model by model API ID.

## API documentation

After starting the service, open [RapiDoc](http://127.0.0.1:8080/api/rpc/swagger/) to inspect the [Swagger JSON](http://127.0.0.1:8080/api/rpc/swagger/api.json) and try unary Connect RPCs. Call `Login` for a session token, then enter the full `Bearer <session-token>` value in the authorization field. Administrative APIs require an administrator session. The model relay uses a separate API key generated in account settings.

Open [docs/api.http](docs/api.http) in an editor that supports HTTP request files. Enter a local test account's email and password, run `Login`, and copy the returned `token` into `@token`. Use `GetAuthMethods` to verify anonymous access and `GetAccount` to verify the session. Use a Connect client for streaming methods. Each method documents its cursors and response events.

Connect errors carry standard status codes and can include a `clara.v1.ErrorDetail` with a stable reason and public parameters. Browser-facing HTTP errors can carry the stable reason in the `Clara-Error-Code` header. Use these identifiers for handling and localization. English error summaries are intended for diagnostics.

RPC contracts and documentation live in `proto/clara/v1/`. The plugins pinned in `go.mod` generate Go Protobuf and Connect code, Swagger JSON, and `docs/api.http` via `go generate .`. Run `(cd web && bun run generate:rpc)` to generate TypeScript with the pinned frontend plugin. The frontend `dev` and `build` commands run this first. The `go generate ./...` command also builds the web assets embedded in the Go binary.

### Upgrade to the shared API prefix

Backend endpoints use the `/api` prefix. Old endpoint URLs return 404. Upgrade the frontend and Go service together and update external callers' configuration.

- Use `https://clara.example.com/api/rpc` as the Connect client's base URL.
- Use `https://clara.example.com/api/v1` as the base URL for OpenAI-compatible clients, including WebSocket clients using the Responses endpoint.
- Register `https://clara.example.com/api/oidc/<name>/callback` with the OIDC provider and start sign-in at `/api/oidc/<name>/start`.
- Update automation senders to use `/api/automations/<rule-id>/inbox`. Copy the webhook address again from the rule details.
- Request new relay upload URLs, download tickets, and log export tickets issued before the upgrade.

In development, Vite proxies `/api` requests to `CLARA_DEV_BACKEND`, which defaults to `http://127.0.0.1:8080`. In production, configure the reverse proxy to forward the `/api` path and the browser's original `Host`, including its port, to the Go service. Enable WebSocket upgrades for the model relay. If the proxy terminates HTTPS, configure it to overwrite `X-Forwarded-Proto` with the external request scheme and restrict Go service access to traffic from the proxy.

Page routes are declared in [`web/app-routes.json`](web/app-routes.json). Frontend navigation, Vite development and preview, and the Go service share this route table.

The production web build supports installation over HTTPS and on localhost. Serve `/manifest.webmanifest` and `/service-worker.js` from the same origin as the app, with the app shell and assets from the same build. The app checks connectivity through `/api/health`. Users can manage updates under **Settings → App**.

Conversation speech playback uses a Connect RPC server stream. Reverse proxies should forward each chunk from `/api/rpc/clara.v1.CloudService/StreamMessageSpeech` and propagate client disconnects. For NGINX, disable buffering on this endpoint with `proxy_buffering off`.

## Execution and storage

The conversation Agent and personal Agent use separate schedulers and share models, file capabilities, and account quotas. The `runs` table stores both kinds of execution, distinguished by run type. `resident_agents` and `resident_events` store the personal Agent's identity and inbox events. The personal Agent calls the model when it has pending input or a routine background check is due.

The personal Agent uses `manage_conversations` to manage ordinary conversations on the same account. It can view archived conversations, create, send on behalf of the user, stop, rename, pin, archive, restore, or delete, and handle model settings, plan mode, questions, plan approval, and queues. The `send` action defaults to `mode=queue`. Supply `mode=steer` to add input to an active turn. Its response includes `dispatch_id`, `message_id`, the status, and the `turn_id` when assigned. Messages and queue items sent on the user's behalf show the personal Agent's current name. The user-facing send API cannot supply that identity.

The `delegations` table stores delegation-to-execution relationships. Completed, failed, stopped, interrupted with an unknown outcome, and canceled delegations each produce a deduplicated internal callback. Result snapshots survive deletion of the destination conversation. The personal Agent reads callbacks and decides what to do next. It delays processing while paused, over quota, or waiting for confirmation. Questions from the conversation Agent notify the personal Agent and release the execution slot while waiting. The personal Agent can answer questions and approve plans. Unknown operation outcomes still require user confirmation. The personal Agent uses `message_send` to tell users about progress and results. Stopping an execution cancels unread delegations associated with it and leaves unrelated queued messages paused. Withdrawing or clearing queued messages, archiving a conversation, or deleting it cancels the corresponding delegations and emits callbacks.

The `messages` table stores permanent message history. The `agent_contexts` table stores the separate working context. Compressing, folding, restarting, or resetting affects only the context. Explicitly deleting a conversation or account deletes its data. `compress_context` stores a summary, and `fold_context` keeps a retrieval hint and the current exchange. `message_search` supports body searches, reading more of the original text in segments, and paginating neighboring messages. It omits reasoning and tool calls. Ordinary conversations keep branch checkpoints. The personal Agent releases its recovery checkpoint after finishing a run and reads the persistent context on its next run.

Saved ordinary conversations and personal Agent chats support feedback on replies. In ordinary conversations, the first manual feedback saves an administrative snapshot through the rated reply, including recorded tool calls and their inputs and outputs. Administrators can still view the snapshot after a feedback change or withdrawal, reply regeneration, or conversation deletion. Each failed ordinary turn automatically records execution-error feedback with structured error details and the conversation and turn IDs. Account deletion removes that account's feedback and snapshots.

Both Agents use Clara Code's prompt assembly framework and read their respective account-level `AGENTS.md` files. The conversation Agent uses the Coding base and supports plan approval and ongoing goals. The personal Agent has its own assistant, companion, and management role prompts. It uses `get_plan` and `update_plan` to manage its task list. Separate prompt windows load workspace rules, important memories, and current task state into model requests. The service validates and stores the windows with the working context.

Prompt and tool guidance live in Markdown templates in `internal/agent/prompts` and are embedded in the Go binary. Go supplies the available tools, run modes, and workspace parameters. Built-in Agent Responses requests combine the base prompt, role, and capability policy in the first `developer` message in `input`, giving upstreams a stable prompt prefix to reuse.

The default personal Agent name is Clara. Use the customization dialog to change it, select a preset avatar, or upload an image. Each model step reads the current name for the personal Agent's system prompt. The personal Agent can reply briefly in web chat after receiving the internal `profile.name_changed` event.

The personal Agent uses a custom animated SVG avatar by default. It stays within a fixed circular boundary, faces forward when idle, and ignores pointer movement. It opens its eyes and smiles when happy, peeks sideways when curious, and shakes its head when refusing, then returns to center. Click or use the keyboard to interact with it. The idle avatar blinks and sometimes looks aside. Typing in the current composer produces an attentive expression without interrupting working or attention states. Reduced motion uses static expressions, and the navigation avatar is always static.

The personal Agent can call `face_expression` to show `gentle`, `happy`, `shy`, `surprised`, `wink`, `concerned`, `love`, `affirm`, `curious`, or `refuse` for four seconds in its web avatar. Affirmation and refusal show attitude independently of execution status. Refreshing, switching conversations, or reconnecting does not replay past expressions.

The personal Agent shares context across web and external chat channels. It discovers destinations and their `attachment_types` with `channel_list` and sends through `message_send(channel, text?, attachments?, reply_to?)`. It replies directly by default and can use `reply_to` to select a message on the same channel. When text is present, each call sends one short plain-text sentence. Code and formatted content go in attachments such as `{"path":"report.pdf","type":"file"}`. Only explicit tool calls deliver personal Agent replies. Each call is persisted, deduplicated, and delivered independently. Check unknown delivery outcomes before retrying. The web UI aggregates all channels and displays the source or destination and delivery state. Ordinary conversations stream replies.

The personal Agent prompt shows how to send web messages and requires the tool for questions, progress, and results. When the model finishes with nonempty text after consuming user or channel input without recording a send, the runtime stores one private reminder so the model can correct it. A second text-only result fails the run. Deliberate empty replies and internal events may stay silent. Internal text stays out of chat history. Checkpoint recovery preserves the correction state, and existing sends are not repeated.

Older messages whose source cannot be confirmed show an unknown historical channel label. Personal Agent RPCs include `GetClara`, `SendClaraMessage`, `GetClaraTimeline`, `WatchClara`, `StopClaraRun`, `ControlClara`, and `RewriteClaraContext`. The original RPCs remain compatible.

- The Agent works in `local:///mnt/space` by default. File tools and local go-bash share the file tree. go-bash has no network access. Use `which` to check sandbox commands. To create a project, select a working folder from **Library → Files**. The conversation Agent mounts it at `/mnt/space` and can browse the account library through the read-only `/mnt/account` mount. Project rules are stored at `/mnt/project/AGENTS.md`. Existing projects with access to the entire library require a folder selection in their project settings.
- The Agent finds published historical attachments on the current account under `/mnt/conversation` or through `message_search`. Attachments from temporary conversations are private to those conversations. Vision-capable models can use `image_view` to open a path or reopen an `image://` reference. Set `lifetime` to `turn` for the next model step, `loop` for the current Agent execution (the default), or `persistent` to load the image in later requests while its reference is in context. Image bytes are loaded for model requests and history holds the reference.
- In **Settings → Personalization → Custom instructions**, edit the personal Agent and conversation Agent rules separately. Each workspace's `/mnt/AGENTS.md` points to the appropriate file. Saved changes take effect on the next model request. Clear a rule to disable it. After upgrading, previous account-wide rules apply to the conversation Agent, and the personal Agent starts with empty rules.
- Manage skills and stickers on separate library pages, mounted at `/mnt/skills` and `/mnt/stickers`. Instruction, skill, and sticker mount points cannot be deleted or renamed. Their contents count toward account storage. Import multiple skills from a ZIP or export them in bulk. Uploading a package with the same name asks for confirmation before replacing the whole package.
- Important memories are maintained under **Settings → Personalization** and mounted at `/mnt/MEMORY.md`. They include persona details, lasting preferences, and important facts. The Agent loads them on the first turn and checks for changes by content digest with each new batch of inputs. Manage long-term memories under **Knowledge spaces → Memory**. Markdown documents are kept directly under `/mnt/index`, for example `/mnt/index/preferences.md`. New memories can use OKF frontmatter. Use `list` to browse up to 50 documents per page and `search` to find up to 12 matches per page, continuing with the cursor. Use `stat` for metadata and `read` for the body. After saving a temporary chat as an ordinary one, the Agent uses account memory starting with the next turn.
- **Library → Conversations** shows files and speech from saved conversations, preserving original file names and displaying the source conversation. Attachments sent from **Files** are stored as independent copies. Deleting a chat can also remove its attachments. The account remembers the last confirmed choice.
- Ordinary files, folders, and conversation files can be moved to the trash in batches. Files continue to count toward storage until permanent deletion or expiration. The default retention is seven days and can be changed in **Administration → Runtime settings**. Skill and sticker deletions and replacements apply immediately.
- Manage account SSH keys and devices under **Settings → Connections**. An account can generate several keys. Select an account key for the connection, install its public key for the login user on the host, and fill in the alias and port. Enter the host fingerprint manually or leave it empty to capture it on the first SSH handshake. Later connections verify the saved fingerprint. Once enabled, both Agents can run commands at `ssh://<alias>/path` and read or write files at `sftp://<alias>/path`. Plan mode can read SFTP paths when the target and every preceding host have saved fingerprints.
- An SSH connection can select another connection on the same account as a jump host to form a multi-hop path. Each hop must be enabled and use its own login user, account key, and trusted host fingerprint. Each intermediate host must allow SSH forwarding to the next hop. Disabling a hop pauses dependent paths.
- When upgrading from a deployment-level SSH key, existing connections show that a key is required. Install the account public key on each host, select it in each connection, and test the connection. After migration, remove the old deployment public key from each target's authorized keys and remove `SECRETS_SSH_PRIVATE_KEY` from the environment.
- `BLOB_BACKEND=localfs` stores objects under `DATA_ROOT/blobs`. Blob storage is independent of the database. Migrate existing objects before switching blob backends.

  With `BLOB_BACKEND=s3fs`, set `S3_BUCKET`, `S3_ACCESS_KEY_ID`, and `S3_SECRET_ACCESS_KEY`. Use a dedicated `S3_PREFIX` per deployment. `S3_REGION` defaults to `us-east-1`. Set the signing region required by your provider. An empty `S3_ENDPOINT` uses the Amazon S3 regional endpoint. A custom endpoint uses path-style addressing. AWS S3 credentials require `s3:ListBucket` on the bucket and `s3:GetObject`, `s3:PutObject`, and `s3:DeleteObject` on the object prefix.

  `S3_UPLOAD_MODE` and `S3_DOWNLOAD_MODE` default to `relay`, which transfers files through the server. With `S3_UPLOAD_MODE=presigned`, the browser uploads with a presigned PUT to a staging prefix in the private bucket. The server verifies the object before publishing it. Configure S3 CORS for the web app origin to allow PUT, `Content-Type`, and `If-None-Match`. The browser automatically sends the signed `Content-Length`. To override `S3_ENDPOINT` for browsers, set `S3_PUBLIC_ENDPOINT` to a browser-accessible path-style S3 API endpoint. `S3_PRESIGN_TTL` defaults to `5m`.

  With `S3_DOWNLOAD_MODE=redirect`, the server checks download credentials before returning a 302. Omit `S3_CDN_URL` to use the browser S3 API endpoint. With a CDN URL, the object key is appended to its base path. `S3_CDN_SIGNED=true` uses a presigned S3 GET. The CDN should forward the path and signed query parameters as received and respect private response caching rules. If the origin uses a different Host, set `S3_CDN_SIGNING_HOST` to the actual origin Host. Allow cross-origin GET from the web app origin so editors can read text. A standard Cloudflare R2 custom domain cannot validate R2 S3 presigned URLs on its own.

  With `S3_CDN_SIGNED=false`, set a separate `S3_CDN_PUBLIC_BUCKET` and map the CDN base URL to it. The delivery and private buckets use the same S3 API and signing region. Server credentials must allow writes and cleanup on the delivery bucket. Public URLs serve copies from the delivery bucket and work for anyone who has the URL. The deployment controls the CDN cache duration.

  Anonymous delivery applies to ordinary files and stickers. Memories, instructions, the index, and skill ZIP archives keep using private URLs. Add lifecycle rules for `.transfers/` under `S3_PREFIX` in the private bucket and for `downloads/` in the delivery bucket. Set their retention longer than the signature lifetime.

  New objects use SHA-512 content digests as names and are checked against IEEE CRC32. Existing SHA-256 objects remain readable and eligible for deduplication under their original keys, so upgrades can leave them in place.

  When upgrading from earlier versions, move `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, and any temporary `AWS_SESSION_TOKEN` to `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY`, and `S3_SESSION_TOKEN`, respectively. Deployments previously using AWS configuration files, SSO, or IAM roles must source credentials through the deployment system and set the same variables. Restart after rotating temporary credentials. Keep the same bucket, prefix, and endpoint to access existing objects.
- Set `OIDC_PROVIDERS` to enable OIDC. Register a full callback URL with the provider for each web origin, such as `https://clara.example.com/api/oidc/<name>/callback`. For local development, use HTTP on `localhost` or `127.0.0.1`. Users explicitly link external identities in **Account and security**. OIDC reauthentication for sensitive actions requires provider support for `max_age=0` and an `auth_time` claim.
- Set `ACCOUNT_PASSKEYS=true` to enable passkeys. Passkeys are bound to the current web domain. Use a stable HTTPS domain in production or `http://localhost:8080` locally. Before changing domains, make sure users can still sign in with a password or linked OIDC identity so they can add a passkey on the new domain.
- Email address changes use SMTP. Set `SMTP_ADDR` and `SMTP_FROM`. If authentication is required, also set `SMTP_USERNAME` and `SMTP_PASSWORD`. The default is `SMTP_TLS_MODE=starttls`. Use `tls` for a direct TLS connection. Users reauthenticate before verifying a new address. The old address receives a notice after the change, and other sessions are revoked.
- Open **Administration** from the settings sidebar. Create a model channel and configure Responses, Chat Completions, or both. Then create an exposed model and order its candidates. Each candidate may use one key or all enabled keys. Automatic mode tries candidates in order. Manual mode tries keys only for the selected candidate. The gateway passes matching protocols through and uses `clara-code/pkg/model/relay` to convert between protocols. It supports Responses compaction and WebSockets. Clients use a separate API key generated in account settings. Cached continuation context is isolated by account. Clients must resend context if the cache is lost.
- Channel keys, custom headers, and JSON parameters are encrypted with `SECRETS_CONFIG_KEY`. Custom headers override default authorization and are also used when fetching upstream `/v1/models`. A model can have a fixed reasoning effort and a display name. The Agent sends the fixed reasoning effort to the upstream, and an empty display name uses the default name. Request-level reasoning settings take precedence over channel parameters.
- Set `BILLING_CURRENCY` before startup. The example uses `CNY`. The ledger currency is saved when the database is initialized. Model prices are per million tokens. The default price and each pricing period have a name. Administrative request logs retain the price selected when the request began and its final amount.
- A subscription tier in runtime settings can have multiple auto-resetting quota windows or unlimited usage. Administrators can activate, renew, switch, or end subscriptions and adjust balances in account management. Billable requests use the subscription first and the account balance when the subscription cannot cover the request. Users can see quota usage, balances, and their own model requests in **Settings → Usage**.
- When editing a model in Administration, configure recurring prices for whole weekdays or time ranges in the model's time zone. For example, use one price all day Monday, Wednesday, and Friday, and another from 17:00 to 22:00 on Tuesday, Thursday, and Saturday. A period includes its start time and excludes its end. If it ends earlier than it starts, it continues into the next day. Periods cannot overlap. Other times use the base price. Request logs record the price selected at the request start time.
- Request logs retain completed requests for 30 days and up to 100,000 records by default. Audit retention defaults to 90 days. In Administration, set retention, filter by date range, or export JSONL. An administrator can clear completed requests in a specified range.
- Request logs capture full input and output text by default. Administrators can turn it off in the retention policy, which also sets separate input and output size limits of 2 MiB each by default. Text exceeding a limit is discarded on that side. JSONL exports metadata by default and can optionally include saved bodies.
- Set `SPEECH_HTTP_URL` for Breeze TTS. Manage its voices and generation settings in **Administration → Runtime settings → Speech**. `SPEECH_WS_URL` accepts `ws://`, `wss://`, and the corresponding `http://` and `https://` forms. If it is unset, the service discovers the WebSocket port from the Breeze health endpoint.
- Enable `web_search` by setting `WEB_SEARCH_PROVIDER` and restarting. For `openserp`, set `WEB_SEARCH_OPENSERP_BASE_URL` to the instance URL. For `deepseek`, set `WEB_SEARCH_DEEPSEEK_API_KEY`. `WEB_SEARCH_DEEPSEEK_API_BASE_URL` defaults to `https://api.deepseek.com`. Set `WEB_SEARCH_FETCH_ENABLE=true` to also enable `web_fetch` with the selected provider.
- Runtime logs go to stderr and are colored by level in interactive terminals. `STD_LOG_LEVEL` defaults to `info`, and `DEBUG=true` enables local debug logging. Set `LOG_FILE` to also write JSON logs. The deployment handles log rotation.
- Set `GLUGLOG_ENDPOINT` to batch runtime logs to Gluglog. `GLUGLOG_TENANT_ID` defaults to `default`. `GLUGLOG_LEVEL` controls the upload level independently and defaults to `info`.

### Chat channels

To enable the deployment's shared Telegram bot, set `TELEGRAM_BOT_TOKEN` and the MTProto application credentials `TELEGRAM_API_ID` and `TELEGRAM_API_HASH` from [my.telegram.org](https://my.telegram.org). Restart after changing the configuration. Clara stores the Telegram session in the database using `SECRETS_CONFIG_KEY` and replaces cached authorization when the Telegram credentials change.

Open the personal Agent chat, select the details button in the upper-right corner, and choose a platform. A Telegram pairing code can be used once and expires after 30 minutes. Send the code by itself in a direct chat, or send `/pair@bot-username pairing-code` in a group. The web app refreshes the binding after the bot confirms it. Group members can invoke the personal Agent in the group and see its replies there. WeChat uses iLink QR pairing.

Telegram and WeChat support text, ordinary attachments, and images. WeChat also supports voice transcription input. Desktop device integration is reserved at the device boundary.

Telegram can send attachments as `file`, `image`, `sticker`, `voice`, `audio`, or `video`. Static JPEG, PNG, and WebP images can be sent as stickers. Generated WAV files can be sent as voice messages. Choose `audio` for MP3 or AAC M4A and `video` for H.264 MP4 with AAC or no audio. WeChat can send `file` and `image` attachments.

The Agent receives the channel, chat type, and available sender identity with each new message. Message references in the Agent context use short IDs, including references to older messages.

When upgrading from the HTTP-based Telegram integration, let the old instance finish processing its queued updates, then stop it before starting the new instance with the MTProto credentials. The first MTProto connection starts from Telegram's current update state. Shared-bot bindings carry over for the same bot ID. Older manual Telegram bindings require pairing again. Enterprise WeChat routes are retired on startup and their chat history remains readable.

During the short ID upgrade, stop older instances before starting the new version. New records receive short IDs, and existing stored IDs and links continue to work.

### Team knowledge spaces

Personal files, skills, stickers, and long-term memory appear at the top of the **Knowledge spaces** sidebar. Invite a registered account from a file, folder, or skill action menu. File and folder shares support viewing or editing, and skill shares are read-only. Recipients accept invitations in **Shared with me** and confirm the shared skill version the Agent may use. Spaces you create or that others share with you appear below. The **Create** menu creates pages, folders, and spaces or uploads files. The trash at the bottom holds deleted personal files, Wiki pages, and knowledge spaces.

Create a team Wiki under **Knowledge spaces** and invite registered accounts by email. Editors can make changes together in real time, and viewers can read pages. A page directory's `page.md` stores YAML metadata and Markdown in OKF format. Pages can have child pages and attachments. Bodies and attachments count toward the creating account's storage quota. Files added from a personal library are managed as separate copies in the space.

All execution Agents can access knowledge spaces available to the account, including the personal Agent, ordinary conversations, automations, temporary chats, and isolated projects. Space roles determine allowed operations. Viewers can read, editors can maintain pages, and owners can manage the space. Plan mode and research subagents use read-only tools. Use `@` references and project knowledge bases to select priority sources. Space permissions are independent of the project's file sandbox, library, and memory isolation. Knowledge changes submitted in a temporary chat are saved as well.

The conversation panel at the bottom of a space or page is a shortcut to an ordinary conversation. It shares the conversation, history, and message queue with the full chat view. It defaults to the most recent conversation for the space and can also create or switch conversations. The conversation's `meta.context` records the associated space. Messages sent from a page also capture its current context. Switching views or updating the default context leaves prior submissions' targets intact.

The Agent uses general file tools under `/mnt/wiki` to create, edit, and move pages and manage the trash. Body edits and metadata changes check separate versions. Tool writes and idempotency receipts commit in the same transaction. Upgrades migrate each page's current content and sharing relationships and remove old comments and historical body snapshots. Live collaboration retains recent synchronization steps, and older connections can reload the current content.

Page bodies are limited to 256 KiB. Attachments follow the single-file limit in runtime settings. The web build embeds the collaboration codec in the Go binary. After editor changes, run `bun run generate:wiki` in `web` before backend tests. For a 10,000-page catalog and search check, run `CLARA_WIKI_SCALE_TEST=1 go test ./internal/knowledge -run TestWikiCatalogScale -v`. Set `TEST_POSTGRES_DSN` to test PostgreSQL as well.

### Automations

Create a sidebar rule and enter the task for the personal Agent to perform when it receives the event. Cron rules use five fields, default to UTC, and can specify a time zone in the expression. Use **Run now** to execute a cron rule once, including paused rules. IMAP connects through TLS to public mail servers and uses an account username and application password. It starts collecting new mail after the first connection and resumes from the last processed position.

HTTP and IMAP messages appear in the rule's inbox. Messages are marked read when the personal Agent loads them into its execution context. Add messages manually to an enabled rule to trigger the personal Agent. Deleting a message cancels delivery if it has not reached the personal Agent.

Copy the HTTP inbox address and token from the rule details. Tokens are stored encrypted and can be displayed or copied from the details. Existing tokens keep accepting messages after an upgrade. Use **Reset token** to issue a new token that can be displayed, then update the sender. External systems can post arbitrary JSON up to 64 KiB. Optional `subject`, `topic`, and `body` string fields supply the title, topic, and message text.

```sh
curl 'https://clara.example.com/api/automations/<rule-id>/inbox' \
  -H 'Authorization: Bearer <inbox-token>' \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: incident-123' \
  -d '{"topic":"payments","subject":"Service alert","body":"Check the payment queue"}'
```

A `202` confirms acceptance and returns the event `id`. Retry with the same `Idempotency-Key` and original body to obtain the original receipt, even after the message has been deleted. Using the same key with a different body or submitting a new message while the rule is paused returns `409`.

#### Heartbeat

Open **Automations → 心跳** to see the next run, heartbeat memory, and the messages sent during each run. The service waits `AGENT_TICK_INTERVAL` after each run by default (`2h`). The personal Agent can request an earlier run.

Each heartbeat is one personal Agent run with its usual tools, including messaging and any configured web tools. The Agent chooses whether to review recent chats, feedback, or followed topics, whether to update memory, and whether to send a message. Add followed topics or URLs under **关注** or ask the personal Agent to manage them. Saving a changed follow schedules a heartbeat, and its displayed check time reflects the Agent's report of an actual review.

## Verification

```sh
go generate ./...
go build ./...
go test ./...
go test -race ./...
go vet ./...
protoc --proto_path=proto --fatal_warnings --descriptor_set_out=/dev/null proto/clara/v1/*.proto
(cd web && bun run build && bun test)
```

Go tests use local Telegram MTProto, SSH/SFTP, S3-compatible HTTP, and model relay fixtures. Production credentials are unnecessary.

For added or changed frontend features, verify the affected flows in a browser with suitable browsers and viewports. Start the service with a temporary data directory. Use `go run . server --demo` when testing model interactions. Follow the [interaction checks in DESIGN.md](DESIGN.md#narrow-screens-and-interaction-checks).

Run the face-state unit tests separately with `(cd web && bun test ./face-state.test.ts)`. Start `(cd web && bun run dev)` and open `/face-preview.html` to interactively verify ten expressions, run states, typing responses, actual sizes, and reduced motion. The preview is for development only.

### Verify the Ent persistence layer

Ent schemas live in `ent/schema/`. Run `go generate ./ent` to generate with the pinned `go tool ent`. This works offline after the Go dependency cache is populated, without scripts, the Atlas CLI, or hosted services.

The `go test -v ./internal/db/entstore` command uses temporary SQLite by default. To run the PostgreSQL cases, set `TEST_POSTGRES_DSN` to a local database dedicated to testing. The test user must be able to create schemas. Tests create and remove a separate temporary schema and explicitly skip PostgreSQL if the DSN is missing. To verify a migrated data directory, stop its service, complete SQLite checkpointing, set `CLARA_MIGRATED_SNAPSHOT` to the directory, and run `go test ./internal/db/entstore -run TestMigratedSnapshot`. The test modifies only a copy and starts no background work.
