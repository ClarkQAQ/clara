# Developing Clara Cloud

Build from the repository root with Go 1.27.4, Bun, and `protoc`. Follow the [local setup guide](README.md#local-setup) before running the service.

The service entry point is `cmd/clara-cloud`. Server code lives in `internal/server`, and `web` contains the React application. Both Cloud and Code use the shared Go packages under `pkg`.

The repository maintains the Cloud shell sandbox in `pkg/go-bash`. The verification script downloads dependencies and uses a temporary module manifest to invoke `go mod verify` with the downloaded names of replacement modules. Running `go mod verify` directly triggers a [known Go verification issue for short module paths](https://github.com/golang/go/issues/49118).

## Verification

```sh
go generate ./...
go build ./...
go test ./...
go test -race ./...
go vet ./...
protoc --proto_path=proto --fatal_warnings --descriptor_set_out=/dev/null proto/cloud/v1/*.proto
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
