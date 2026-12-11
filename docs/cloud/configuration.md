# Cloud configuration

Startup environment variables are listed in [`.env.example`](../../.env.example). See [local setup](README.md#local-setup) for the first startup.

## Runtime settings

In **Administration → Runtime settings**, configure account registration, session lifetime, Agent concurrency, subscription tiers, file and storage quotas, trash retention, and Breeze voices and generation parameters. The database stores the settings, and the audit log records changes. Session lifetime applies to newly issued sessions. Shortening trash retention can expire Wiki pages and knowledge spaces that already exceed the new retention period. Ordinary files follow the expiration recorded at deletion. Environment variables configure the Breeze address, database connection, and startup keys.

## Blob storage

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

- Open **Administration** from the settings sidebar. Create a model channel and configure Responses, Chat Completions, or both. Then create an exposed model and order its candidates. Each candidate may use one key or all enabled keys. Automatic mode tries candidates in order. Manual mode tries keys only for the selected candidate. The gateway passes matching protocols through and uses `clara/pkg/model/relay` to convert between protocols. It supports Responses compaction and WebSockets. Cached continuation context is isolated by account. Clients must resend context if the cache is lost.
- Each account has one model relay API key. Users can copy or rotate it in **Account and security → API keys**. Clara encrypts readable keys with `SECRETS_CONFIG_KEY`. The first read of a key stored only as a digest issues a copyable replacement and immediately invalidates the old key.
- Channel keys, custom headers, and JSON parameters are encrypted with `SECRETS_CONFIG_KEY`. Custom headers override default authorization and are also used when fetching upstream `/v1/models`. A model can have a fixed reasoning effort and a display name. The Agent sends the fixed reasoning effort to the upstream, and an empty display name uses the default name. Request-level reasoning settings take precedence over channel parameters.
- Set `BILLING_CURRENCY` before startup. The example uses `CNY`. The ledger currency is saved when the database is initialized. Model prices are per million tokens. The default price and each pricing period have a name. Administrative request logs retain the price selected when the request began and its final amount.
- A subscription tier can have a fixed duration or remain active until an administrator switches or ends it. Its usage allowance can include multiple auto-resetting quota windows or unlimited usage. Administrators can activate, renew, switch, or end subscriptions and adjust balances in account management. Billable requests use the subscription first and the account balance when the subscription cannot cover the request. Users can see quota usage, balances, and their own model requests in **Settings → Usage**.
- The default tier in runtime settings starts automatically for newly created accounts, including password registrations, first-time OIDC and Nostr sign-ins, accounts created by administrators, and new accounts created during JSON backup imports. An import that includes runtime settings uses the imported default tier. Changing the default tier affects future accounts.
- When editing a model in Administration, configure recurring prices for whole weekdays or time ranges in the model's time zone. For example, use one price all day Monday, Wednesday, and Friday, and another from 17:00 to 22:00 on Tuesday, Thursday, and Saturday. A period includes its start time and excludes its end. If it ends earlier than it starts, it continues into the next day. Periods cannot overlap. Other times use the base price. Request logs record the price selected at the request start time.

## Request and audit logs

- Request logs retain completed requests for 30 days and up to 100,000 records by default. Audit retention defaults to 90 days. In Administration, set retention, filter by date range, or export JSONL. An administrator can clear completed requests in a specified range.
- Request logs capture full input and output text by default. Administrators can turn it off in the retention policy, which also sets separate input and output size limits of 2 MiB each by default. Text exceeding a limit is discarded on that side. JSONL exports metadata by default and can optionally include saved bodies.

## Speech and web tools

- Set `SPEECH_HTTP_URL` for Breeze TTS. Manage its voices and generation settings in **Administration → Runtime settings → Speech**. `SPEECH_WS_URL` accepts `ws://`, `wss://`, and the corresponding `http://` and `https://` forms. If it is unset, the service discovers the WebSocket port from the Breeze health endpoint.
- Enable `web_search` by setting `WEB_SEARCH_PROVIDER` and restarting. For `openserp`, set `WEB_SEARCH_OPENSERP_BASE_URL` to the instance URL. For `deepseek`, set `WEB_SEARCH_DEEPSEEK_API_KEY`. `WEB_SEARCH_DEEPSEEK_API_BASE_URL` defaults to `https://api.deepseek.com`. Set `WEB_SEARCH_FETCH_ENABLE=true` to also enable `web_fetch` with the selected provider.

## Service logs

- Runtime logs go to stderr and are colored by level in interactive terminals. `STD_LOG_LEVEL` defaults to `info`, and `DEBUG=true` enables local debug logging. Set `LOG_FILE` to also write JSON logs. The deployment handles log rotation.
- Set `GLUGLOG_ENDPOINT` to batch runtime logs to Gluglog. `GLUGLOG_TENANT_ID` defaults to `default`. `GLUGLOG_LEVEL` controls the upload level independently and defaults to `info`.
