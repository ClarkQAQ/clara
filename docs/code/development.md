# Develop Clara Code

Start at [the CLI entry point](../../cmd/clara-code) and follow the layer you need to change. The terminal and ACP host share the runtime and local session store.

| Responsibility | Source |
| --- | --- |
| Parse commands and start a host | [CLI](../../modules/cli/code) · [Coding host](../../modules/coding/code) |
| Render conversations and load settings | [Terminal host](../../modules/terminal/code) · [Settings](../../modules/settings/code) |
| Decode keys, wrap text, render Markdown and paginate scrollback | [TUI](../../pkg/tui) |
| Start an ACP child, scope forms and translate MCP connections | [ACP transport](../../pkg/core/acptransport) |
| Store and resume conversations | [Code store](../../modules/coding/code/store) · [Ent schema](../../modules/coding/schema/code) |
| Connect a device and exchange messages | [Device agent](../../modules/devices/code) · [Wire types](../../pkg/appwire) · [Desktop protocol](../../pkg/appwire/desktop) |
| Reuse the agent loop, providers and tools | [Go packages](core.md) · [Package boundaries](package-boundaries.md) · [Prompt lifecycle](prompts.md) · [Examples](../../examples) |

The terminal host freezes the transcript for **Ctrl+O** and handles key bindings, saved output and draft restoration. `tui.NewPager` indexes the wrapped rows of each block. Use `GoTo` for one-based navigation and `Reflow` after changing the rendering width. `tui.Screen` paints the live frame on the primary screen. The host decides when a long page needs native scrollback.

The ACP host owns session storage, authentication and extension methods. `acptransport.SessionOutput` copies the configured metadata key into the standard form session field. `acptransport.MCPServers` converts stdio and Streamable HTTP connections for the session.

## Build and verify

Use a toolchain compatible with [go.mod](../../go.mod). Run from the repository root.

```sh
sh scripts/verify-go-modules.sh
go build -o clara-code ./cmd/clara-code
./clara-code --demo
```

For CLI and shared Go changes run `sh scripts/check-code.sh`. It covers unit and race tests, vet and lint for the CLI, shared packages and examples, then builds the CLI and examples. See the [repository guidelines](../../AGENTS.md) for targeted checks. Example hosts use the separate `CLARA_CORE_*` settings.

- **Terminal changes.** Run the platform PTY or tmux tests for resize, cursor placement, paste, attachments, rewind and native scrollback. Check IME composition and real clipboard behavior in VS Code and a native terminal. The automated clipboard checks use mock adapters and a private named macOS pasteboard.
- **Session changes.** Use a temporary `CLARA_CODE_HOME`. The database is `sessions.sqlite3`. Edit the schema, then use `go generate ./ent` to regenerate the independent Code and Cloud clients.
- **Cloud changes.** Test sign-in across CLI, terminal, ACP and the device connector with `go test ./modules/settings/code ./modules/coding/code ./modules/cli/code ./modules/devices/code ./internal/server -run 'Cloud|Desktop|Device|Login|Logout'`.

## Session history upgrades

The first open of an older `sessions.sqlite3` upgrades the Ent schema and imports missing messages under the migration lock. The importer processes 100 completed turns per transaction to bound each write and loads one display transcript at a time. Forks share the same turn. Existing message positions stay valid. Older text retains `unknown` or `truncated` coverage where the complete original is unavailable. An unreadable transcript stays intact and contributes an empty `unknown` entry so other sessions remain accessible.

A failed upgrade resumes from committed turns on the next open. The store records version 1 in `code_data_migrations` only after it verifies that all completed turns have archive rows. SQLite `user_version` and the former Goose schema version are preserved. Active turns use normal checkpoint recovery. Search and original-message reads no longer import history. Upgrade all writers before continuing to use a shared Code home.

Run `go test ./modules/coding/code/store -run '^$' -bench '^BenchmarkHistoryUpgrade$' -benchtime=1x -count=3 -benchmem` to compare the first open, first search, reopen and subsequent searches on 512 older turns.

## Cloud integration

The device agent owns authorization, the shared `cloud.json` session and the login and connector locks under `cloud/`. Only the [device connector](../device-agent/README.md) opens the reverse WebSocket. The `device` command and Windows File Explorer launch share the same lock and installation ID.

Settings resolve the virtual catalog through `GET /api/desktop/models`. The Responses adapter posts to `/api/desktop/responses`. Files, commands, attachments, compaction and session state stay on the Code host. [Connection protocol](../cloud/api.md#clara-code-sign-in)

## Publishing

A push to `master` or a manual run on that branch starts **Publish Clara Code, Container and Cloud**. Re-run the original jobs to retry a commit. Full Git history supplies the version `r<commit count>.g<12-character commit hash>`. To set a local build's reported version use `go build -o clara-code -ldflags '-X main.version=VERSION' ./cmd/clara-code`.

[GitHub](../../.github/workflows/release.yml) builds archives for six host platforms in parallel. [Forgejo](../../.forgejo/README.md) builds them on one runner. Both use [build-code.sh](../../scripts/release/build-code.sh) and publish `SHA256SUMS`. The [release guide](../../scripts/release/README.md) covers the Clara Code archives and the separate Cloud and Container Docker images.

The tray ships in the same executable on Windows, macOS and Linux. To cross-compile, set `CGO_ENABLED=0`, `GOOS` and `GOARCH`, for example `CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -o clara-code.exe ./cmd/clara-code`. Keep the Windows console subsystem for terminal use. After editing the [Windows manifest](../../cmd/clara-code/clara-code.exe.manifest), run `go generate ./cmd/clara-code` to refresh the embedded resources for both architectures.

The [icon](images/clara-code-icon.png) and [wordmark](images/clara-code-wordmark.png) are in this guide's image directory.
