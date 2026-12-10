# Cloud HTTP and Connect APIs

After starting the service, open [RapiDoc](http://127.0.0.1:8080/api/rpc/swagger/) to inspect the [Swagger JSON](http://127.0.0.1:8080/api/rpc/swagger/api.json) and try unary Connect RPCs. Call `Login` for a session token, then enter the full `Bearer <session-token>` value in the authorization field. Administrative APIs require an administrator session. The model relay uses a separate API key generated in account settings.

Open [docs/api.http](../api.http) in an editor that supports HTTP request files. Enter a local test account's email and password, run `Login`, and copy the returned `token` into `@token`. Use `GetAuthMethods` to verify anonymous access and `GetAccount` to verify the session. Use a Connect client for streaming methods. Each method documents its cursors and response events.

Connect errors carry standard status codes and can include a `cloud.v1.ErrorDetail` with a stable reason and public parameters. Browser-facing HTTP errors can carry the stable reason in the `Clara-Error-Code` header. Use these identifiers for handling and localization. English error summaries are intended for diagnostics.

RPC contracts and documentation live in `proto/cloud/v1/`. Run `go generate ./cmd/clara-cloud` to generate Go Protobuf and Connect code in `internal/rpc/cloud/v1/`, Swagger JSON, and `docs/api.http` with the plugins pinned in `go.mod`. Run `(cd web && bun run generate:rpc)` to generate TypeScript with the pinned frontend plugin. The frontend `dev` and `build` commands run this first. The `go generate ./...` command also builds the web assets embedded in the Go binary.

## Reverse proxies and the WebUI

In development, Vite proxies `/api` requests to `CLARA_DEV_BACKEND`, which defaults to `http://127.0.0.1:8080`. In production, configure the reverse proxy to forward the `/api` path and the browser's original `Host`, including its port, to the Go service. Enable WebSocket upgrades for the model relay. If the proxy terminates HTTPS, configure it to overwrite `X-Forwarded-Proto` with the external request scheme and restrict Go service access to traffic from the proxy.

Page routes are declared in [`web/app-routes.json`](../../web/app-routes.json). Frontend navigation, Vite development and preview, and the Go service share this route table.

The production web build supports installation over HTTPS and on localhost. Serve `/manifest.webmanifest` and `/service-worker.js` from the same origin as the app, with the app shell and assets from the same build. The app checks connectivity through `/api/health`. Users can manage updates under **Settings → App**.

Conversation speech playback uses a Connect RPC server stream. Reverse proxies should forward each chunk from `/api/rpc/cloud.v1.CloudService/StreamMessageSpeech` and propagate client disconnects. For NGINX, disable buffering on this endpoint with `proxy_buffering off`.

## Clara Desktop

Desktop checks compatibility with `GET /api/desktop/status`. It opens the Cloud authorization page at `/desktop/authorize` in the system browser. A signed-in browser calls `POST /api/desktop/authorize` with the loopback redirect URI and PKCE challenge. Desktop exchanges the returned code through `POST /api/desktop/token` with its verifier and persistent `device_id`. A successful exchange replaces any session for the same account and Desktop installation. The `platform` and `device_name` fields identify the installation in the session list.

Forward WebSocket upgrades on `/api/desktop/connect`. Desktop initiates the connection using its Cloud Desktop session. Browser requests to `POST /api/desktop/devices` and `POST /api/desktop/call` discover and address devices on the current account. The connected device owns the execution and transcript. An offline device retains its listing and becomes available after reconnecting. Route device requests and WebSocket connections to the same Cloud process.

Desktop model requests use `POST /api/desktop/models/v1/responses` and `POST /api/desktop/models/v1/responses/compact`. Preserve response streaming and disconnect handling in the proxy. These endpoints use the Cloud Agent model catalog and account billing. Cloud request logs retain usage metadata for Desktop model requests, and the transcript stays on the device.
