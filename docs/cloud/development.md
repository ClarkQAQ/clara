# Developing Clara Cloud

Build from the repository root with Go, Bun and Node.js for Vite. See [go.mod](../../go.mod) for the minimum Go version. Run `(cd web && bun install --frozen-lockfile)` to install Buf and the frontend dependencies before generation. Follow the [local setup guide](README.md#local-setup) before running the service.

The service entry point is `cmd/clara-cloud`. Server code lives in `internal/server`, and `web` contains the React application. Both Cloud and Code use the shared Go packages under `pkg`.

The repository maintains the Cloud shell sandbox in `pkg/go-bash`. The verification script downloads dependencies and uses a temporary module manifest to invoke `go mod verify` with the downloaded names of replacement modules. Running `go mod verify` directly triggers a [known Go verification issue for short module paths](https://github.com/golang/go/issues/49118).

## Verification

```sh
go generate ./...
go build ./...
go test ./...
go test -race ./...
go vet ./...
bun web/node_modules/.bin/buf lint
(cd web && bun run build)
```

Go tests use local Telegram MTProto, SSH/SFTP, S3-compatible HTTP, and model relay fixtures. Production credentials are unnecessary.

The Web build checks types and bundles the application. Whoever changes a page must open the affected area in a browser and inspect a screenshot of it. For interaction changes, exercise the affected flow and inspect screenshots of its key states. Keep screenshots outside the project and discard them after viewing. Follow the [interaction checks in DESIGN.md](../../DESIGN.md#narrow-screens-and-interaction-checks) for relevant scenarios and viewports. Start the service with a temporary data directory. Use `go run ./cmd/clara-cloud server --demo` when checking model interactions.

For avatar changes, open `/debug/clara-face` on the running Cloud or Vite server to check the affected expressions, run states, typing responses, sizes, or reduced motion. The preview is available without signing in.

### Verify interactive replies

In an ordinary chat on the demo server, send `UI_TEST` for a dashboard and form, `HTML_TEST` for a streamed animation, or `HTML_CODE_TEST` for a manual example. Use the Go-served web build to check the preview page at `/api/html-preview` with production response headers. Pause the animation, expand it, switch to code, and return to the preview. The animation should stay paused until you resume or rerun it.

Send `HTML_FILE_TEST` with Plan Mode off or in the personal Agent's web chat to create and send an HTML file. In ordinary chats the reply includes an attachment link. Pause the preview and follow the link to verify that the same page expands. Open the filename to check the library viewer and its source editor.

### Verify the Ent persistence layer

Cloud's [Ent schemas](../../ent/cloud/schema) and generated client live under `ent/cloud/`. The database lifecycle and transaction helpers live in `internal/store/cloud/`. Run `go generate ./ent` to regenerate the independent Cloud and Code clients with the pinned `go tool ent`. This works offline after the Go dependency cache is populated, without scripts, the Atlas CLI, or hosted services.

The `go test -v ./internal/store/cloud` command uses temporary SQLite by default. To run the PostgreSQL cases, set `TEST_POSTGRES_DSN` to a local database dedicated to testing. The test user must be able to create schemas. Tests create and remove a separate temporary schema and explicitly skip PostgreSQL if the DSN is missing. To verify a current installation, stop its service, complete SQLite checkpointing, set `CLARA_INSTALLATION_SNAPSHOT` to the directory, and run `go test ./internal/store/cloud -run TestInstallationSnapshot`. The test modifies only a copy and starts no background work.

### Verify the unified file layout

Test fresh initialization and restart on SQLite and PostgreSQL. An installation from before the unified file layout requires [a fresh database and a v1 administration import](upgrades.md). `TestPreviousFileLayoutIsNeverAltered` checks that the incompatible table is left intact. `TestAdminBackupRoundTrip` covers preview, configuration changes and import.

Run the large catalog and traversal checks with a temporary data directory. The tests create their own fixtures.

```sh
CLARA_WIKI_SCALE_TEST=1 go test -v ./internal/blob ./internal/knowledge ./internal/agentfs -run 'TestAccountStorageSearchScale|TestWikiCatalogScale|TestScanManyMarkdownFiles|TestDirectoryListingsPastTenThousandEntries'
```

See [storage](storage.md) for the persisted fields and [collaboration](collaboration.md) for the in-memory state and client protocol.

### Verifying the library grid

Run `go test ./internal/blob ./internal/server -run 'TestGrid|TestLibraryGrid|TestImageMetadataIngestion|TestBlurHash|TestTransferPreviewBlurHash|TestS3DirectUploadImageBlurHash'` with SQLite and repeat with `TEST_POSTGRES_DSN` set to a dedicated test database. Check the query plans for the parent lookup and the partitioned cover query. For the browser checks, build the production WebUI and use an isolated data directory. Keep screenshots outside the repository and delete them after inspection.

1. Seed a directory with 5,000 OKF entries, 3,000 images, 1,000 folders and 1,001 other files. Copy the first 1,000 entries to a comparison directory. Repeat with 10,001 images, documents and folders in separate directories. Include empty folders, mixed covers, identical timestamps, portrait images, wide images and invalid images.
2. Record browser, viewport, device scale, refresh rate, storage backend and cache state. Compare five cold and five repeat visits. Measure time to the first usable cards separately from image completion. A suggested regression threshold is a median within 1.2 times the smaller directory's median.
3. Walk both sort orders to the end. Compare all IDs in order against the fixture, including the last single entry on page 201. On a 60 Hz display, check for a 95th percentile frame interval below 33.4 ms, long tasks and growing DOM counts near entries 1,000 and 9,000. Inspect requests for batched covers, thumbnail reuse, cancellation, and absence of original downloads or per-document reads.
4. Delay the thumbnail and preview download responses. Verify that new images show an oriented BlurHash with a moving highlight in the grid, stacks, list, trash, image search, viewer and chat attachments. Reduced motion keeps the placeholder static. Check the old icon fallback for images without a hash and stop the animation on success or failure. The browser decodes a canvas up to 24 pixels on its long side in `preview-image.tsx` to keep per-card work small even for large sources.
5. Open a file, page and folder near a page boundary and a deep row. With identical dimensions and content, the first visible ID should match on return within two CSS pixels. Test returning to an evicted row, changing sort and search, dropping a request, selecting across pages, keyboard focus and menu placement. Repeat in both themes and on a 390-pixel touch viewport after rotation. Check shared folders and separately restore, purge and clear temporary trash items.

The grid uses the native scrollbar for all loaded rows. `library-grid.tsx` mounts the viewport, one extra row on either side and any focused or menu-owning item. `library-pages.ts` retains IDs and page cursors and targets 12 resident pages of metadata for reverse scrolling. The first page, the continuation page, visible rows and interactive selections can keep pages resident. Returning to other rows reloads their metadata. The list view can continue across those same boundaries. In `library-thumbnail.tsx`, each grid, list or image search runs up to four thumbnail downloads concurrently and targets 96 recent object URLs to reuse nearby images. Active cards keep their URLs until released. Unmounting cancels pending work and revokes the URLs. These rendering and cache budgets do not truncate the directory.
