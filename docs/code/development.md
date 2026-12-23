# Developing Clara Code

## Repository layout

`cmd/clara-code` provides the CLI entry point. The CLI, coding host, terminal, settings, and session implementations live in `internal/cli`, `internal/coding`, `internal/terminal`, `internal/setting`, and `internal/store/code`. Reusable mechanisms live in `pkg/core`, `pkg/model`, `pkg/tool`, and `pkg/util`. Public packages are independent of Clara's application layer. See [Public Go Packages](core.md) for assembly details and [examples](../../examples) for runnable programs.

The CLI and shared packages use the `clara` Go module. Build from the repository root with Go 1.27.4. Framework examples continue to use their `CLARA_CORE_*` settings. The [development guide](../../AGENTS.md) defines package placement and verification requirements. The base prompt's source is documented in [Prompt and Context Architecture](prompts.md#local-codex-comparison).

Project graphics include the [mascot icon](images/clara-code-icon.png) and [wordmark](images/clara-code-wordmark.png).

## Build and verify

`sh scripts/check-code.sh` checks the Code application and shared Go packages. To build the CLI and set the reported version, run `go build -o clara-code -ldflags '-X main.version=VERSION' ./cmd/clara-code`.

Terminal regression tests cover inline image markers, atomic editing, asynchronous insertion anchors, deletion, resize, cursor placement, and native scrollback. Clipboard tests use mocked platform adapters and a private named macOS pasteboard. Verify OS IME and clipboard behavior manually in VS Code and Linux desktop sessions.

## Cloud integration

`internal/deviceagent` owns the browser authorization flow, the shared login in `<Clara Code home>/cloud/state.json`, and the foreground device connection. The login and device locks are independent. Only `clara-code device` starts the reverse connection. Tests should use a temporary `CLARA_CODE_HOME`.

`internal/setting` resolves the virtual provider and reads the account catalog via `GET /api/desktop/models`. The Responses adapter sends inference requests to `POST /api/desktop/responses`. `pkg/appwire` defines the shared catalog, device and ACP extension types. The coding host keeps tools, context management, attachments and session state local. Run `go test ./internal/setting ./internal/coding ./internal/cli ./internal/server -run 'Cloud|Desktop'` for the integration cases.

## Session storage

Clara Code uses `internal/store/code/` and the `ent/code/` client to store conversation checkpoints, turns, and task records in `sessions.sqlite3`. Edit the [Code schemas](../../ent/code/schema), run `go generate ./ent` to regenerate both independent clients, and include the generated code with schema changes. The module pins Ent and golangci-lint for use through `go tool`.

## Publishing

Each push to `master` runs **Publish Clara Code and Cloud**. To publish manually, run the workflow on `master`. Rerun the original jobs to retry a commit. The release tag, package version and CLI version use `r<commit count>.g<12-character commit hash>` from the full history.

The [GitHub workflow](../../.github/workflows/release.yml) builds six targets in parallel and publishes the verified archives together in one release. [Forgejo](../../.forgejo/README.md) builds the same targets on one runner and publishes a generic package. Both use the [shared build script](../../scripts/release/build-code.sh) and publish one `SHA256SUMS` file.
