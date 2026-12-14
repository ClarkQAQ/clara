# Cloud HTTP and Connect APIs

After starting the service, open [RapiDoc](http://127.0.0.1:8080/api/rpc/swagger/) to inspect the [Swagger JSON](http://127.0.0.1:8080/api/rpc/swagger/api.json) and try unary Connect RPCs. Call `Login` for a session token, then enter the full `Bearer <session-token>` value in the authorization field. Administrative APIs require an administrator session. Each account has one model relay API key. Copy the key and the base URL (`<origin>/api/v1`) from **Settings → Security**. You can also retrieve the key with `GetAPIKey`. By default, `GetAPIKey` replaces a digest-only key and returns the new key. Set `readOnly` to `true` to preserve the existing key and receive only its metadata when the token is unavailable.

Open [docs/api.http](../api.http) in an editor that supports HTTP request files. Enter a local test account's email and password, run `Login`, and copy the returned `token` into `@token`. Use `GetAuthMethods` to verify anonymous access and `GetAccount` to verify the session. Use a Connect client for streaming methods. Each method documents its cursors and response events.

Connect errors carry standard status codes and can include a `cloud.v1.ErrorDetail` with a stable reason and public parameters. Browser-facing HTTP errors can carry the stable reason in the `Clara-Error-Code` header. Use these identifiers for handling and localization. English error summaries are intended for diagnostics.

RPC contracts and documentation live in `proto/cloud/v1/`. Run `go generate ./cmd/clara-cloud` to generate Go Protobuf and Connect code in `internal/rpc/cloud/v1/`, Swagger JSON, and `docs/api.http` with the plugins pinned in `go.mod`. Run `(cd web && bun run generate:rpc)` to generate TypeScript with the pinned frontend plugin. The frontend `dev` and `build` commands run this first. The `go generate ./...` command also builds the web assets embedded in the Go binary.

## Tool channels

Use `ListToolChannels`, `PutToolChannel`, and `DeleteToolChannel` with an administrator session. Omit the ID on create. For updates and deletion, supply the ID and current revision. Omit `secret` on update to retain the saved key. The response reports only `hasSecret`. Each instance has its own `enabled` flag.

Use `UpdateBillingCatalog` to select a channel by ID or disable each tool. Tier entitlements also accept `inherit`. The public catalog and account overviews report effective availability. Tool requests have a separate `kind` and `quantity` in usage records. See [tool pricing](configuration.md#tool-channels) for the units.

`RecognizeSpeech` accepts one complete recording in `audio` and returns `text` and `durationMs`. The account needs an active `asr` channel. Use binary Connect for the WebUI or base64 for the JSON representation of the bytes. Allow up to 8 MiB of audio plus encoding overhead on this route when configuring a reverse proxy. The RPC creates no conversation or attachment.

## Reverse proxies and the WebUI

In development, Vite proxies `/api` requests to `CLARA_DEV_BACKEND`, which defaults to `http://127.0.0.1:8080`. In production, configure the reverse proxy to forward the `/api` path and the browser's original `Host`, including its port, to the Go service. Enable WebSocket upgrades for the model relay. If the proxy terminates HTTPS, configure it to overwrite `X-Forwarded-Proto` with the external request scheme and restrict Go service access to traffic from the proxy.

Page routes are declared in [`web/app-routes.json`](../../web/app-routes.json). Frontend navigation, Vite development and preview, and the Go service share this route table.

File and directory IDs use the `libfile_` prefix. Use the ID returned by the library or workspace APIs in entry selectors, transfers, and file URLs such as `/spaces?file=libfile_01h2xcejqtf2nbrexx3vqjhp41`.

The production web build supports installation over HTTPS and on localhost. Serve `/manifest.webmanifest` and `/service-worker.js` from the same origin as the app, with the app shell and assets from the same build. The app checks connectivity through `/api/health`. Users can manage updates under **Settings → App**.

Conversation speech playback uses a Connect RPC server stream. Reverse proxies should forward each chunk from `/api/rpc/cloud.v1.CloudService/StreamMessageSpeech` and propagate client disconnects. For NGINX, disable buffering on this endpoint with `proxy_buffering off`.

## Connected device Agents

The device-side implementation lives in [internal/deviceagent](../../internal/deviceagent). A host application supplies a credential store, a browser opener, and the Clara Code executable.

A device client checks the protocol version with `GET /api/desktop/status` and opens `/desktop/authorize` in the browser. After the user approves, the browser sends the loopback redirect URI and PKCE challenge to `POST /api/desktop/authorize`. The client exchanges the returned code at `POST /api/desktop/token` using its verifier and persistent `device_id`. A successful exchange replaces the previous device session for the same account and installation. The `platform` and `device_name` fields identify the device in the session list.

The device initiates a WebSocket connection to `/api/desktop/connect` using its device session. The Cloud web interface discovers devices on the current account with `POST /api/desktop/devices` and sends requests to a selected device with `POST /api/desktop/call`. The device runs the Agent in a shared folder and keeps its transcript locally. An offline device retains its listing and becomes available after reconnecting. Forward WebSocket upgrades and route device requests and connections to the same Cloud process.

Device model requests use `POST /api/desktop/models/v1/responses` and `POST /api/desktop/models/v1/responses/compact`. Preserve response streaming and disconnect handling in the proxy. These endpoints use the Cloud Agent model catalog and account billing. Cloud request logs retain usage metadata for device model requests.
