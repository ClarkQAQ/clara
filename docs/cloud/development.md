# Develop Clara Cloud

Follow [local setup](README.md#local-setup) to install Go, Bun and Node.js, verify dependencies and generate the first web build. Run Go commands from the repository root. Use a separate data directory and the keys and currency from setup.

## Run the development servers

Start a test server in one terminal. The demo flag selects a deterministic model for local development.

```sh
DATA_ROOT="$(mktemp -d)" go run ./cmd/clara-cloud server --demo
```

Start the web app in another terminal and open the URL printed by Vite.

```sh
(cd web && bun run dev)
```

Vite forwards `/api` to `http://127.0.0.1:8080`. If that port is in use, set `LISTEN=127.0.0.1:8090` on the server and `CLARA_DEV_BACKEND=http://127.0.0.1:8090` for Vite. To test the embedded UI, build the web app first and open the Go service directly.

## Check web chunks

The Vite config and the service worker share the app routes. Keep explicit file extensions and JSON import attributes in the config's import graph. Run `(cd web && bunx vite --configLoader native)` to check native loading.

[The web build](../../web/build-chunks.ts) warns above 500 kB per minified JavaScript chunk before compression (1 kB = 1,000 bytes). This covers both HTML entries, their static dependencies, application code and mixed chunks. Rolldown can only split between modules. A few prebuilt document, diagram and image libraries exceed 500 kB in a single module. Their package budgets apply only to isolated, dynamically loaded modules. Vite reports sizes above the largest budget and the build plugin checks the smaller budgets. Warnings do not truncate output or fail the build.

When upgrading these libraries, check the static imports in `web/dist/.vite/manifest.json` and the precache list in `web/dist/service-worker.js`. Keep the chat module available offline and heavy format readers out of the initial download and precache. The service worker matches same-origin files under `/assets/versioned/` by their content-hashed URLs so that Vite preview's `Vary: Origin` header does not prevent offline module loads.

## Find the right source

| Responsibility | Start here |
| --- | --- |
| Module selection | [Built-ins and forks](../modules.md) · [Generator](../../cmd/clara-modules) |
| Process, routes and RPCs | [Cloud entry point](../../cmd/clara-cloud) · [Server](../../internal/server) · [Contracts](../modules.md#contracts-and-data) |
| Agent behavior | [Cloud Agent module guide](agent-modules.md) · [Assembly](../../modules/agent/cloud/agent.go) · [Shared runtime](../code/core.md) · [Remote shell](../../modules/chat/agent/shell) · [Terminals](../../modules/terminal/agent) · [Workspace files](../../modules/storage/cloud/agentfs) |
| Persistence | [Ent schemas](../modules.md#contracts-and-data) · [Store and transactions](../../internal/store/cloud) · [Account preferences](../../modules/settings/cloud/preferences) · [File storage](storage.md) |
| React application | [App and routing](../../web/src/app) · [Features](../../modules) · [Design guide](../../DESIGN.md) |

## Shared network transport

Use [the shared HTTP client](../../pkg/util/httputil/client.go) with the current HTTP timeout for ordinary requests. When the caller owns the deadline, use `httputil.Client(0)` and pass that context to the request. Configure a dedicated pool with `httputil.NewTransport()` and `httputil.Wrap(tr)` only when the caller needs distinct protocol options.

For HTTPS targets behind HTTP or HTTPS proxies, [the tunnel setup](../../pkg/util/httputil/connect.go) performs CONNECT under the request context. This avoids Go's internal one-minute CONNECT timer. Proxy selection still uses the configured resolver, including environment bypass rules. Proxy credentials stay on CONNECT. Separate pools isolate proxy routes, and Go handles target TLS, protocol negotiation and connection reuse. Canceling a setup closes the pending socket. After setup, an HTTP/2 request can end independently of other streams. Proxy policy, remote disconnects and network errors can still end a request.

Keep the local [WebSocket](../../third_party/websocket/CLARA.md) and [ACP](../../third_party/acp-go-sdk/CLARA.md) module replacements and licenses in source distributions. The WebSocket patch lets active Ping and Pong processing inherit caller cancellation. Upstream teardown and diagnostic timers apply after a close or a failed handshake. The ACP patch removes a fixed line limit in both directions. Inspect upstream APIs before refreshing either dependency. The patch notes describe the runtime files to refresh and the exact changes to reapply. A build uses the checked-in modules with the default Go toolchain.

Run these checks after updating transport dependencies. Local pipe tests advance a virtual clock across the former 60-second proxy and five-second control frame limits. A loopback proxy tests HTTP/2 negotiation and reuse.

```sh
sh scripts/verify-go-modules.sh
go test ./pkg/util/httputil
go test ./modules/containers/cloud -run 'TestNodeStreamsSurviveDelayedPong|TestContainerCommitOutlivesTransferIdle'
go test ./pkg/core -run 'TestACPLargeExtensionRoundTrip|TestACPFrameChunksPreserveToolAndHistory'
```

## Verification

Start with the packages and flows affected by the change. Model, Telegram MTProto, SSH/SFTP and S3 tests use local fixtures. The [module verification script](../../scripts/verify-go-modules.sh) uses a temporary manifest with resolved replacement names to work around [Go's short-path verification issue](https://github.com/golang/go/issues/49118).

| Change | Regenerate or check |
| --- | --- |
| Protobuf | `go generate ./cmd/clara-cloud` for Go, Connect, Swagger and HTTP examples. `(cd web && bun run generate:rpc)` for TypeScript. Both run Buf lint first. See [client generation](api.md#generate-clients). |
| Ent schema | `go generate ./ent` runs the pinned Ent tool for both independent clients. It works offline with a populated Go cache. |
| Web | `(cd web && bun run build)` checks translations, types and bundling and updates `web/dist`. Use `go build -o clara-cloud ./cmd/clara-cloud` to embed the result. |
| Cloud Go package | Run `go test` and `go vet` on affected packages. Add `go test -race` for concurrency changes. |
| Shared runtime or CLI | Run `sh scripts/check-code.sh` and follow [Code development](../code/development.md). |

For repository-wide changes use the full generation and build path. Add the full race suite for cross-cutting concurrency changes.

```sh
go generate ./...
go build ./...
go test ./...
go vet ./...
go test -race ./...
```

### Measure workspace operations

Run the same fixtures and toolchain on each revision. Use a separate test database for PostgreSQL. Without `TEST_POSTGRES_DSN`, the workspace benchmarks use SQLite and local object storage.

```sh
go test ./modules/storage/cloud/agentfs ./modules/chat/cloud/workspace -run '^$' -bench '^BenchmarkWorkspace' -benchtime=1x -count=5 -benchmem
go test ./modules/chat/cloud/workspace -run '^$' -bench '^BenchmarkRemoteShell' -benchtime=1x -count=5 -benchmem
go test ./pkg/tool/shell -run '^$' -bench '^BenchmarkWorkspaceShellOutput$' -benchmem -count=3
```

The [file benchmarks](../../modules/storage/cloud/agentfs/benchmark_test.go) read the last 4 KiB of a 64 MiB + 1 byte file, stream the complete object and copy it within the account. Copy throughput measures logical data, since a same-store copy can reuse the original object. The [remote fixtures](../../modules/chat/cloud/workspace/workspace_benchmark_test.go) count SSH connections for a directory copy and measure time to the first output callback on a loopback connector and an SSH test server. The [output benchmark](../../pkg/tool/shell/shell_benchmark_test.go) isolates text processing and in-memory storage. Compare medians and ranges. `B/op` measures cumulative allocations, excluding setup. Measure peak resident memory separately using prebuilt test binaries.

### Check the model gateway

Run `go test ./modules/models/cloud ./internal/server -run '^TestCodex'` for local OAuth, credential transfer, routing, billing and streaming fixtures.

To check a running [model gateway](api.md#model-gateway), set `BASE_URL` to the Cloud URL ending in `/api/v1` or a standalone relay URL ending in `/v1`. Set `OPENRESPONSES_API_KEY` to a test client key. From the [Open Responses checkout](https://github.com/openresponses/openresponses/blob/dce9ddb91921427c2ba06901c7dfaf0cc7056799/bin/compliance-test.ts), run the following command with your model alias in place of `coding`.

```sh
bun bin/compliance-test.ts --base-url "$BASE_URL" --model coding
```

The pinned suite covers 10 HTTP and schema cases and 7 WebSocket cases. The local interoperability checks used Codex CLI 0.180.0 with `wire_api = "responses"` and `supports_websockets = true`, plus the `openai` JavaScript SDK 7.82.1 for streaming and non-streaming Chat Completions. The fixtures simulate the upstream. Verifying live sign-in, token renewal, model access and quotas requires a Codex subscription.

### Replay collaboration and delivery

Run these checks from the repository root. The workspace replay verifies that reconnecting preserves a read proposal, a blocking question, an asynchronous question during execution and an unread reply across four chats.

```sh
go test -v ./internal/server -run 'TestWorkspace(DecisionReplay|TracksOpenDecisionsAfterRead|RequiresReviewForUncertainDeviceTick)'
go test ./modules/channels/cloud -run TestMessageDeliveryOrderingRetryAndRouteInvalidation
go test -count=1 -v ./modules/coding/code -run '^TestDelegationReplay$' | go run ./scripts/compare-replays
go test ./pkg/core/prompt -run TestSummaryCandidate -bench BenchmarkSummaryCandidate
go test ./modules/coding/code/store -run '^$' -bench '^BenchmarkHistoryArchive$' -benchtime=1x -count=3
```

The [comparison command](../../scripts/compare-replays/main.go) accepts verbose replay output or one JSON observation per line. Match each scenario and optional trial ID across every strategy and model pair. Each observation needs `scenario`, `strategy` and a boolean `passed`. Include `model` and `worker_model` to distinguish pairings. Missing matches, duplicate trials and mixed currencies fail the comparison. An observed miss, wrong branch, duplicate effect or wrong delivery overrides a passing verdict.

Time fields are sums in microseconds. First useful result and first streamed byte are separate measurements. Count all model calls, workers, checks and rework. Supply `cost_micros` in millionths of the stated `currency` including failures and discarded candidates. Cost per pass divides the whole cost by the number of passing tasks. A null total means at least one observation lacks the metric. Report zero cache reads only when explicitly measured. Deterministic fixture timings and call counts cannot establish production cost or latency. Hold model choice and execution mode constant when comparing compaction policies.

### Local replay results

| Fixture | Observed result |
| --- | --- |
| Four Cloud chats on SQLite and PostgreSQL | Only the blocking question changed the run state to waiting. The asynchronous question left its run active, and reading the proposal preserved its pending status. |
| [Four workspace tasks](../code/core.md#repeatable-delegation-comparison) per strategy | Each strategy passed all four tasks with three file appends and no rework. Direct execution made 13 model calls. Delegation made 28 with either worker alias. |
| [Background summary](../code/core.md#evaluate-background-summaries) | Synchronous compaction made one foreground call. Reuse moved that call to the background. Invalidating the candidate required both calls. |
| [Code history](../../modules/coding/code/store/history_bench_test.go) | Ten turns with about 300,000 UTF-8 bytes per request and per reply grew the median closed SQLite file from 6,512,640 to 12,529,664 bytes across three runs with and without original messages. |

The storage comparison used the same workload on the display-only version and the version with originals. The command above measures the checked-out version. The size difference depends on message length and the fraction retained in display excerpts.

### Check the web app

Follow the [interaction checks](../../DESIGN.md#narrow-screens-and-interaction-checks). Open the affected area, operate each changed flow and inspect screenshots of the resulting states. Keep verification captures outside the project and discard them after inspection. For avatar changes, visit `/debug/clara-face` without signing in and check expressions, run states, typing, size and reduced motion.

### Verify interactive replies

Use the server started with `--demo`. Send these exact messages in ordinary chat.

| Message | What to inspect |
| --- | --- |
| `QUESTION_UI_TEST SYNC` | Select a color and check that the second question opens immediately. Go back, change the color, type a custom response and send. Verify the two answers arrive together. Reload and copy the original group. Check that it includes the options and excludes the answers. |
| `PLAN_TEST ASK` | Verify the question toolbar stays above the answer card. Answer and open the original question's menu after the plan appears. Check the quote preview and branch from the question. The branch should end at the question with no answer card or plan. |
| `QUESTION_UI_TEST GROUP` | Reopen the asynchronous group from the timeline. Verify the same navigation and check that the sidebar has no separate question list. |
| `UI_TEST` | A dashboard and form. Confirm controls update the draft. |
| `HTML_TEST` | A streamed animation. Pause, expand, switch to code and back. It should stay paused until you resume or rerun. |
| `HTML_CODE_TEST` | A code example with a manual Run action. |
| `HTML_FILE_TEST` | With Plan mode off, check the attachment link expands the existing preview. Open the filename to inspect the library source editor. Also try personal web chat. |

Use the Go-served build to check `/api/html-preview` with production response headers.

### Maintain translations

Use stable dotted tags such as `library.selection.count`. Keep [browser labels](../../web/src/shared/i18n/messages) and [outbound messages](../../internal/i18n) separate. Named placeholders must match in both languages. Keep stored identifiers, error reasons and user content independent of translated labels.

1. Add English and Simplified Chinese entries in the owning feature. Register new groups in [catalog.ts](../../web/src/shared/i18n/catalog.ts). Use `t(tag, values)` or `rich(tag, values)` for React elements. Use `{count}` with English `one` and `other` forms.
2. In Go, declare the tag, add both templates and resolve the recipient's language at delivery time.
3. Run `(cd web && bun run check:i18n)` and `go test ./internal/i18n`. The build also checks tag references and parameters. Try switching with an open draft and reloading offline on desktop and mobile.

### Verify the Ent persistence layer

Run `go test -v ./internal/store/cloud` for temporary SQLite tests. Set `TEST_POSTGRES_DSN` to a dedicated local test database for PostgreSQL cases. The user must be able to create schemas. Tests create and remove temporary schemas and skip PostgreSQL explicitly when the variable is absent.

For an installation snapshot, stop Cloud, finish SQLite checkpointing and point `CLARA_INSTALLATION_SNAPSHOT` at the directory. Run `go test ./internal/store/cloud -run TestInstallationSnapshot`. It works on a copy without starting background jobs.

When testing stop recovery, run `go test -race ./modules/agent/cloud/recovery -run TestStoppedToolRecoveryKeepsLargeExchangeAndPromptWindow`. The live stop worker uses `persist_timeout` (five seconds by default) per attempt to acquire the transaction, account and conversation locks so contention cannot stall dispatch indefinitely. This wait in `settleStoppingTurn` ends once the locks are held. On timeout the turn stays in `stopping` for a scheduler retry. Rebuilding a large checkpoint can take longer. Startup recovery uses the caller's context.

### Verify the unified file layout

Exercise fresh initialization and restart on both databases. `TestPreviousFileLayoutIsNeverAltered` checks that incompatible files remain untouched. `TestAdminBackupRoundTrip` covers preview and import for the [administration migration](upgrades.md#start-the-new-release). Check [collaboration](collaboration.md) separately for in-memory editor state.

The scale fixtures include a 10,003-file walk using one stored object to isolate traversal, pagination and cancellation from upload cost.

```sh
CLARA_WIKI_SCALE_TEST=1 go test -v ./modules/storage/cloud ./modules/knowledge/cloud ./modules/storage/cloud/agentfs -run 'TestAccountStorageSearchScale|TestWikiCatalogScale|TestScanManyMarkdownFiles|TestDirectoryListingsPastTenThousandEntries'
```

### Verify the library grid

Run the grid checks on SQLite, then repeat with `TEST_POSTGRES_DSN`. Inspect the parent lookup and partitioned cover query plans.

```sh
go test ./pkg/tool/fs/image ./modules/storage/cloud ./internal/server -run 'TestGrid|TestLibraryGrid|TestImageMetadataIngestion|TestReadEXIFOrientation|TestBlurHash|TestTransferPreviewBlurHash|TestS3DirectUploadImageBlurHash'
```

Use the production build and isolated data for a browser check.

1. Seed a directory with 5,000 OKF entries, 3,000 images, 1,000 folders and 1,001 other files. Copy the first 1,000 entries to a comparison directory. Repeat with 10,001 images, documents and folders in separate directories. Include empty folders, mixed covers, identical timestamps, portrait images, wide images and invalid images.
2. Record browser, viewport, device scale, refresh rate, storage backend and cache state. Compare five cold and five repeat visits. Measure time to the first usable cards separately from image completion. A suggested regression threshold is a median within 1.2 times the smaller directory's median.
3. Walk both sort orders to the end. Compare all IDs in order against the fixture, including the last single entry on page 201. On a 60 Hz display, check for a 95th percentile frame interval below 33.4 ms, long tasks and growing DOM counts near entries 1,000 and 9,000. Inspect requests for batched covers, thumbnail reuse, cancellation, and absence of original downloads or per-document reads.
4. Delay the thumbnail and preview download responses. Verify that new images show an oriented BlurHash with a moving highlight in the grid, stacks, list, trash, image search, viewer and chat attachments. Reduced motion keeps the placeholder static. Check the old icon fallback for images without a hash and stop the animation on success or failure. The browser decodes a canvas up to 24 pixels on its long side in `preview-image.tsx` to keep per-card work small even for large sources.
5. Open a file, page and folder near a page boundary and a deep row. With identical dimensions and content, the first visible ID should match on return within two CSS pixels. Test returning to an evicted row, changing sort and search, dropping a request, selecting across pages, keyboard focus and menu placement. Repeat in both themes and on a 390-pixel touch viewport after rotation. Check shared folders and separately restore, purge and clear temporary trash items.

The grid uses the native scrollbar for all loaded rows. `library-grid.tsx` mounts the viewport, one extra row on either side and any focused or menu-owning item. `library-pages.ts` retains IDs and page cursors and targets 12 resident pages of metadata for reverse scrolling. The first page, the continuation page, visible rows and interactive selections can keep pages resident. Returning to other rows reloads their metadata. The list view can continue across those same boundaries. In `library-thumbnail.tsx`, each grid, list or image search runs up to four thumbnail downloads concurrently and targets 96 recent object URLs to reuse nearby images. Active cards keep their URLs until released. Unmounting cancels pending work and revokes the URLs. These rendering and cache budgets do not truncate the directory.
